// Package service holds every business rule; pages, REST, MCP and workers call it.
package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/githost"
)

type Options struct {
	Catalog         *githost.Client
	HookSetup       *githost.Client
	DefaultAssignee string
	BaseURL         string
	ReportLimit     int
	CommentLimit    int
	StorageLimit    int64
	ReportsPerIP    int
	CodexAvailable  bool
	MailEnabled     bool
	MailDomain      string
	GiteaURL        string
	SecretKey       []byte
}

type Service struct {
	pool  *pgxpool.Pool
	q     *db.Queries
	opt   Options
	log   *slog.Logger
	files FileStore
	Hooks Hooks
	now   func() time.Time
}

// Hooks lets metrics observe commands without importing them here.
type Hooks struct {
	Changed func(operation, source, result string)
	Abuse   func(channel, decision string)
}

type FileStore interface {
	Delete(key string) error
}

func New(pool *pgxpool.Pool, opt Options, log *slog.Logger, files FileStore) *Service {
	s := &Service{pool: pool, q: db.New(pool), opt: opt, log: log, files: files, now: time.Now}
	s.Hooks.Changed = func(string, string, string) {}
	s.Hooks.Abuse = func(string, string) {}
	return s
}

func (s *Service) Queries() *db.Queries        { return s.q }
func (s *Service) Pool() *pgxpool.Pool         { return s.pool }
func (s *Service) DefaultAssignee() string     { return s.opt.DefaultAssignee }
func (s *Service) BaseURL() string             { return s.opt.BaseURL }
func (s *Service) Options() Options            { return s.opt }
func (s *Service) SetClock(f func() time.Time) { s.now = f }

type Tx struct {
	*db.Queries
	pgx.Tx
	s       *Service
	actor   *Actor
	project *uuid.UUID
	quiet   bool
}

const maxTries = 3

func (s *Service) tx(ctx context.Context, a *Actor, fn func(*Tx) error) error {
	var err error
	for try := range maxTries {
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			return fn(&Tx{Queries: db.New(tx), Tx: tx, s: s, actor: a})
		})
		if !transient(err) {
			break
		}
		time.Sleep(time.Duration(try+1) * 20 * time.Millisecond)
	}
	return translate(err)
}

func transient(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "40001" || pg.Code == "40P01")
}

func translate(err error) error {
	var pg *pgconn.PgError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgx.ErrNoRows):
		return domain.ErrNotFound
	case errors.As(err, &pg) && pg.Code == "23505":
		return domain.Conflict("already_exists", "This already exists")
	case errors.As(err, &pg) && (pg.Code == "23503" || pg.Code == "23514"):
		return domain.ErrInvalid
	}
	return err
}

// missing tells an absent row from a real failure.
func missing(err error) bool { return errors.Is(translate(err), domain.ErrNotFound) }

// run executes a command once per idempotency key and replays its stored result.
func run[T any](ctx context.Context, s *Service, a *Actor, op string, in any, fn func(*Tx) (T, error)) (T, error) {
	var out T
	if a.User == nil {
		return out, domain.ErrUnauthorized
	}
	err := s.tx(ctx, a, func(tx *Tx) error {
		replayed, err := tx.replay(ctx, a, op, in, &out)
		if err != nil || replayed {
			return err
		}
		if out, err = fn(tx); err != nil {
			return err
		}
		return tx.remember(ctx, a, out)
	})
	result := "ok"
	if err != nil {
		var zero T
		out, result = zero, domain.AsError(err).Code
	}
	s.Hooks.Changed(op, a.Source, result)
	return out, err
}

func (tx *Tx) replay(ctx context.Context, a *Actor, op string, in, out any) (bool, error) {
	if a.Key == uuid.Nil {
		return false, nil
	}
	body, err := json.Marshal(in)
	if err != nil {
		return false, err
	}
	print := sha256.Sum256(append([]byte(op+"\n"+a.Target+"\n"), body...))
	n, err := tx.StartIdempotent(ctx, a.subject(), a.Key, op, print[:])
	if err != nil || n == 1 {
		return false, err
	}
	saved, err := tx.GetIdempotent(ctx, a.subject(), a.Key)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(saved.Fingerprint, print[:]) {
		return false, domain.ErrMismatch
	}
	if saved.ProjectID != nil {
		if _, err := tx.access(ctx, *saved.ProjectID); err != nil {
			return false, err
		}
	}
	return true, json.Unmarshal(saved.Response, out)
}

func (tx *Tx) remember(ctx context.Context, a *Actor, out any) error {
	if a.Key == uuid.Nil {
		return nil
	}
	body, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return tx.FinishIdempotent(ctx, a.subject(), a.Key, body, tx.project)
}

func one[T any](ctx context.Context, q db.DBTX, sql string, args ...any) (T, error) {
	rows, _ := q.Query(ctx, sql, args...)
	v, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[T])
	return v, translate(err)
}

func many[T any](ctx context.Context, q db.DBTX, sql string, args ...any) ([]T, error) {
	rows, _ := q.Query(ctx, sql, args...)
	v, err := pgx.CollectRows(rows, pgx.RowToStructByName[T])
	return v, translate(err)
}

// Secret returns a random secret and the hash that is safe to store.
func Secret(prefix string) (string, []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	secret := prefix + base64.RawURLEncoding.EncodeToString(b)
	return secret, Hash(secret)
}

func Hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

func ptr[T any](v T) *T { return &v }

func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

func same[T comparable](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

func raw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}
