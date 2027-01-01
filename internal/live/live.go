// Package live orders committed events and streams them to open pages.
package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/metrics"
	"go.akarpov.ru/goish/internal/service"
)

const (
	batch      = 500
	keepAlive  = 20 * time.Second
	audienceT  = 5 * time.Second
	queue      = 64
	perVisitor = 30
	maxClients = 5000
)

// Relay gives events a number after their commit, so readers never skip a late transaction.
func Relay(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) {
	listen(ctx, pool, log, "goish_outbox", time.Second, func() error {
		for {
			n := 0
			err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				q := db.New(tx)
				if err := q.RelayLock(ctx); err != nil {
					return err
				}
				rows, err := q.SequenceOutbox(ctx)
				if n = len(rows); err != nil || n == 0 {
					return err
				}
				_, err = tx.Exec(ctx, "notify goish_events")
				return err
			})
			if err != nil || n < batch {
				return err
			}
		}
	})
}

// listen runs work on every notification and at least once per interval.
func listen(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger, channel string, every time.Duration, work func() error) {
	for ctx.Err() == nil {
		err := func() error {
			c, err := pool.Acquire(ctx)
			if err != nil {
				return err
			}
			defer c.Release()
			if _, err := c.Exec(ctx, "listen "+channel); err != nil {
				return err
			}
			defer func() { _, _ = c.Exec(context.WithoutCancel(ctx), "unlisten *") }()
			for {
				if err := work(); err != nil {
					return err
				}
				wait, cancel := context.WithTimeout(ctx, every)
				_, err := c.Conn().WaitForNotification(wait)
				cancel()
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil && !errors.Is(err, context.DeadlineExceeded) {
					return err
				}
			}
		}()
		if err != nil && ctx.Err() == nil {
			log.Warn("event listener restarts", "channel", channel, "error", err)
			select {
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
			}
		}
	}
}

// Listen exposes the same loop to background workers.
func Listen(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger, channel string, every time.Duration, work func() error) {
	listen(ctx, pool, log, channel, every, work)
}

type client struct {
	actor *service.Actor
	out   chan db.Outbox
	drop  chan struct{}
	once  sync.Once
}

func (c *client) close() { c.once.Do(func() { close(c.drop) }) }

type audience struct {
	public  bool
	members []uuid.UUID
	at      time.Time
}

type Hub struct {
	pool    *pgxpool.Pool
	svc     *service.Service
	log     *slog.Logger
	mu      sync.Mutex
	clients map[*client]bool
	cache   map[uuid.UUID]audience
	last    int64
	done    chan struct{}
}

func NewHub(svc *service.Service, log *slog.Logger) *Hub {
	return &Hub{pool: svc.Pool(), svc: svc, log: log, clients: map[*client]bool{}, cache: map[uuid.UUID]audience{}, last: -1, done: make(chan struct{})}
}

func (h *Hub) Run(ctx context.Context) {
	defer close(h.done)
	listen(ctx, h.pool, h.log, "goish_events", 2*time.Second, func() error { return h.pump(ctx) })
}

func (h *Hub) pump(ctx context.Context) error {
	q := h.svc.Queries()
	if h.last < 0 {
		last, err := q.LastSeq(ctx)
		if err != nil {
			return err
		}
		h.last = last
	}
	for {
		rows, err := q.EventsAfter(ctx, &h.last, batch)
		if err != nil {
			return err
		}
		for _, e := range rows {
			h.last = *e.Seq
			if e.Kind == "access" && e.ProjectID != nil {
				h.mu.Lock()
				delete(h.cache, *e.ProjectID)
				h.mu.Unlock()
			}
			h.broadcast(ctx, e)
		}
		if len(rows) < batch {
			return nil
		}
	}
}

func (h *Hub) broadcast(ctx context.Context, e db.Outbox) {
	h.mu.Lock()
	list := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		list = append(list, c)
	}
	h.mu.Unlock()
	for _, c := range list {
		if !h.sees(ctx, c.actor, e) {
			continue
		}
		select {
		case c.out <- e:
		default:
			c.close()
		}
	}
}

// sees applies the same visibility rule as every page.
func (h *Hub) sees(ctx context.Context, a *service.Actor, e db.Outbox) bool {
	if e.Kind == "direct" {
		return false
	}
	if e.UserID != nil && e.Kind != "access" {
		return a.User != nil && a.User.ID == *e.UserID && a.Grant == nil
	}
	if e.ProjectID == nil {
		return false
	}
	if e.Kind == "access" {
		return e.UserID == nil || (a.User != nil && a.User.ID == *e.UserID)
	}
	if a.Grant != nil && !a.Grant.Covers(*e.ProjectID) {
		return false
	}
	au, err := h.audience(ctx, *e.ProjectID)
	if err != nil {
		return false
	}
	return (au.public && e.Kind != "memory" && e.Kind != "agent") || (a.User != nil && slices.Contains(au.members, a.User.ID))
}

func (h *Hub) audience(ctx context.Context, id uuid.UUID) (audience, error) {
	h.mu.Lock()
	a, ok := h.cache[id]
	h.mu.Unlock()
	if ok && time.Since(a.at) < audienceT {
		return a, nil
	}
	a = audience{at: time.Now()}
	err := h.pool.QueryRow(ctx, `select p.visibility = 'public', array(select m.user_id from members m where m.project_id = p.id) || p.owner_id from projects p where p.id = $1`, id).Scan(&a.public, &a.members)
	if err != nil {
		return a, err
	}
	h.mu.Lock()
	h.cache[id] = a
	h.mu.Unlock()
	return a, nil
}

type message struct {
	Kind    string     `json:"kind"`
	Change  string     `json:"change,omitempty"`
	Issue   *uuid.UUID `json:"issue,omitempty"`
	Idea    *uuid.UUID `json:"idea,omitempty"`
	Project *uuid.UUID `json:"project,omitempty"`
	Version int64      `json:"version,omitempty"`
	Thread  string     `json:"thread,omitempty"`
	Message string     `json:"message,omitempty"`
}

func describe(e db.Outbox) []byte {
	var d struct{ Change, Thread, Message string }
	_ = json.Unmarshal(e.Data, &d)
	b, _ := json.Marshal(message{e.Kind, d.Change, e.IssueID, e.IdeaID, e.ProjectID, e.Version, d.Thread, d.Message})
	return b
}

// join keeps one visitor from taking every connection.
func (h *Hub) join(c *client) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	mine := 0
	for o := range h.clients {
		if o.visitor() == c.visitor() {
			mine++
		}
	}
	admin := c.actor.User != nil && c.actor.User.IsAdmin
	if (mine >= perVisitor && !admin) || len(h.clients) >= maxClients {
		return false
	}
	h.clients[c] = true
	return true
}

func (c *client) visitor() string {
	if c.actor.User != nil {
		return c.actor.User.ID.String()
	}
	return c.actor.IP
}

// Serve streams kinds, IDs and versions only; pages load the content with their own rights.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, a *service.Actor) error {
	if !a.Can(service.ScopeIssuesRead) {
		return domain.ErrForbidden
	}
	out := http.NewResponseController(w)
	c := &client{actor: a, out: make(chan db.Outbox, queue), drop: make(chan struct{})}
	if !h.join(c) {
		return domain.ErrRateLimited
	}
	metrics.Streams.Inc()
	defer func() {
		h.mu.Lock()
		delete(h.clients, c)
		h.mu.Unlock()
		metrics.Streams.Dec()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	_ = out.SetWriteDeadline(time.Time{})
	sent, err := h.catchUp(w, r, a)
	if err != nil || out.Flush() != nil {
		return nil
	}
	alive := time.NewTicker(keepAlive)
	defer alive.Stop()
	life := time.NewTimer(10 * time.Minute)
	defer life.Stop()
	for {
		select {
		case e := <-c.out:
			if *e.Seq <= sent {
				continue
			}
			sent = *e.Seq
			_, err = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", sent, describe(e))
		case <-alive.C:
			_, err = fmt.Fprint(w, ": ping\n\n")
		case <-r.Context().Done():
			return nil
		case <-c.drop:
			return nil
		case <-h.done:
			return nil
		case <-life.C:
			return nil
		}
		if err != nil || out.Flush() != nil {
			return nil
		}
	}
}

// catchUp repeats missed events or asks the page to reload its data.
func (h *Hub) catchUp(w http.ResponseWriter, r *http.Request, a *service.Actor) (int64, error) {
	q := h.svc.Queries()
	last, err := q.LastSeq(r.Context())
	if err != nil {
		return 0, err
	}
	from, perr := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if perr != nil {
		_, err = fmt.Fprintf(w, "retry: 2000\nid: %d\ndata: {\"kind\":\"ready\"}\n\n", last)
		return last, err
	}
	first, err := q.FirstSeq(r.Context())
	if err != nil {
		return 0, err
	}
	rows, err := q.EventsAfter(r.Context(), &from, batch)
	if err != nil {
		return 0, err
	}
	if from > last || (first > 0 && from < first-1) || len(rows) == batch {
		_, err = fmt.Fprintf(w, "retry: 2000\nid: %d\ndata: {\"kind\":\"reset\"}\n\n", last)
		return last, err
	}
	if _, err := fmt.Fprint(w, "retry: 2000\n\n"); err != nil {
		return 0, err
	}
	for _, e := range rows {
		from = *e.Seq
		if h.sees(r.Context(), a, e) {
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", *e.Seq, describe(e)); err != nil {
				return from, err
			}
		}
	}
	return from, nil
}
