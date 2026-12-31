// Package testkit gives every test its own PostgreSQL database.
package testkit

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

var (
	once     sync.Once
	template string
	setup    error
	count    atomic.Int64
)

func address(name string) string {
	base := os.Getenv("GOISH_TEST_DATABASE")
	if base == "" {
		base = "postgres://postgres@localhost:5432/postgres?sslmode=disable"
	}
	head, tail, _ := strings.Cut(base, "?")
	return head[:strings.LastIndex(head, "/")+1] + name + "?" + tail
}

func admin(sql string) error {
	ctx := context.Background()
	c, err := pgx.Connect(ctx, address("postgres"))
	if err != nil {
		return err
	}
	defer c.Close(ctx)
	_, err = c.Exec(ctx, sql)
	return err
}

// Database copies a migrated template and removes the copy after the test.
func Database(t testing.TB) (*pgxpool.Pool, string) {
	t.Helper()
	if os.Getenv("GOISH_TEST_DATABASE") == "" {
		t.Skip("set GOISH_TEST_DATABASE to run tests with PostgreSQL")
	}
	once.Do(func() {
		template = fmt.Sprintf("goish_template_%d", os.Getpid())
		if setup = admin("create database " + template); setup == nil {
			setup = db.Migrate(address(template), 0)
		}
	})
	if setup != nil {
		t.Fatal(setup)
	}
	name := fmt.Sprintf("goish_test_%d_%d", os.Getpid(), count.Add(1))
	if err := admin("create database " + name + " template " + template); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(context.Background(), address(name), 20, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		if err := admin("drop database if exists " + name + " with (force)"); err != nil {
			t.Log(err)
		}
	})
	return pool, address(name)
}

// Clean removes the template; call it from TestMain.
func Clean() {
	if template != "" {
		_ = admin("drop database if exists " + template + " with (force)")
	}
}

type noFiles struct{}

func (noFiles) Delete(string) error { return nil }

func Options() service.Options {
	return service.Options{BaseURL: "https://issues.test", ReportLimit: 5, CommentLimit: 20, StorageLimit: 1 << 30, GiteaURL: "https://git.test", MailDomain: "mail.test", MailEnabled: true, SecretKey: []byte("test secret")}
}

func Service(t testing.TB) *service.Service {
	t.Helper()
	pool, _ := Database(t)
	return service.New(pool, Options(), slog.New(slog.NewTextHandler(io.Discard, nil)), noFiles{})
}

// User signs a person in through a made-up provider account.
func User(t testing.TB, s *service.Service, login string) *service.Actor {
	t.Helper()
	u, err := s.SignIn(t.Context(), service.Identity{Provider: "github", Subject: "id-" + login, Login: login, Name: login, Email: login + "@example.test", EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Pool().QueryRow(t.Context(), `update users set can_create = true, created_at = now() - interval '30 days' where id = $1 returning can_create`, u.ID).Scan(&u.CanCreate); err != nil {
		t.Fatal(err)
	}
	return service.As(u, domain.SourceHuman)
}

func Project(t testing.TB, s *service.Service, owner *service.Actor, key string, public bool) service.ProjectView {
	t.Helper()
	in := service.CreateProject{Key: key, Name: key + " project", TimeZone: "UTC"}
	if public {
		in.Visibility, in.PublicReports, in.PublicComments = "public", true, true
	}
	p, err := s.CreateProject(t.Context(), owner, in)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func Issue(t testing.TB, s *service.Service, a *service.Actor, key string, in service.CreateIssue) service.IssueRef {
	t.Helper()
	if in.Title == "" {
		in.Title = "Something to do"
	}
	r, err := s.CreateIssue(t.Context(), a, key, in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func Member(t testing.TB, s *service.Service, owner *service.Actor, key, login, role string) {
	t.Helper()
	if err := s.AddMember(t.Context(), owner, key, login, role); err != nil {
		t.Fatal(err)
	}
}

// With returns a copy of the actor that carries an idempotency key.
func With(a *service.Actor, key uuid.UUID) *service.Actor {
	c := *a
	c.Key = key
	return &c
}

// Token returns an actor limited like a real token.
func Token(a *service.Actor, source string, g service.Grant) *service.Actor {
	c := *a
	g.ID = uuid.NewString()
	c.Source, c.Client, c.Grant = source, "test agent", &g
	return &c
}
