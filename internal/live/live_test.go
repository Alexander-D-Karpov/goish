package live

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testkit.Clean()
	os.Exit(code)
}

type stream struct {
	t      *testing.T
	lines  chan string
	lastID string
	cancel context.CancelFunc
}

func open(t *testing.T, base, who, last string) *stream {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	r, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/?as="+who, nil)
	if last != "" {
		r.Header.Set("Last-Event-ID", last)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	s := &stream{t: t, lines: make(chan string, 100), cancel: cancel}
	go func() {
		defer res.Body.Close()
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			s.lines <- sc.Text()
		}
		close(s.lines)
	}()
	return s
}

func (s *stream) next(wait time.Duration) *message {
	for {
		select {
		case l, ok := <-s.lines:
			if !ok {
				return nil
			}
			if id, ok := strings.CutPrefix(l, "id: "); ok {
				s.lastID = id
			}
			if d, ok := strings.CutPrefix(l, "data: "); ok {
				var m message
				if err := json.Unmarshal([]byte(d), &m); err != nil {
					s.t.Fatal(err)
				}
				return &m
			}
		case <-time.After(wait):
			return nil
		}
	}
}

func (s *stream) issue(n string) {
	s.t.Helper()
	for {
		m := s.next(5 * time.Second)
		if m == nil {
			s.t.Fatal("no event for ", n)
		}
		if m.Kind == "issue" && m.Issue != nil && m.Issue.String() == n {
			return
		}
	}
}

func TestT28Events(t *testing.T) {
	svc := testkit.Service(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go Relay(ctx, svc.Pool(), log)
	hub := NewHub(svc, log)
	go hub.Run(ctx)
	owner, stranger := testkit.User(t, svc, "owner"), testkit.User(t, svc, "stranger")
	testkit.Project(t, svc, owner, "AEGO", false)
	base := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := owner
		if r.URL.Query().Get("as") == "stranger" {
			who = stranger
		}
		_ = hub.Serve(w, r, who)
	}))
	defer func() { stop(); base.CloseClientConnections(); base.Close() }()
	a, b := open(t, base.URL, "owner", ""), open(t, base.URL, "stranger", "")
	if m := a.next(5 * time.Second); m == nil || m.Kind != "ready" {
		t.Fatal(m)
	}
	b.next(5 * time.Second)
	first := testkit.Issue(t, svc, owner, "AEGO", service.CreateIssue{Title: "one"})
	a.issue(first.ID.String())
	if m := b.next(700 * time.Millisecond); m != nil {
		t.Fatalf("a stranger received %+v", m)
	}
	last := a.lastID
	a.cancel()

	late, err := svc.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	insert := `insert into outbox (kind, project_id, issue_id, version) values ('issue', $1, $2, 1)`
	if _, err := late.Exec(ctx, insert, first.ProjectID, first.ID); err != nil {
		t.Fatal(err)
	}
	second := testkit.Issue(t, svc, owner, "AEGO", service.CreateIssue{Title: "two"})
	time.Sleep(300 * time.Millisecond)
	if err := late.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	c := open(t, base.URL, "owner", last)
	c.issue(second.ID.String())
	c.issue(first.ID.String())

	if _, err := svc.Pool().Exec(ctx, `delete from outbox where seq <= $1::bigint + 1`, last); err != nil {
		t.Fatal(err)
	}
	if m := open(t, base.URL, "owner", "0").next(5 * time.Second); m == nil || m.Kind != "reset" {
		t.Fatalf("an old cursor must reset the page: %+v", m)
	}
}
