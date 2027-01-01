package live

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestSocketAccess(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "PRIVATE", false)
	testkit.Project(t, s, a, "OPEN", true)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	token, session, err := s.StartSession(ctx, *a.User, "browser")
	if err != nil {
		t.Fatal(err)
	}
	auth := authn.New(s, nil, 100)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := NewHub(s, log)
	go Relay(ctx, s.Pool(), log)
	go h.Run(ctx)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "issues.test"
		req, err := auth.API(r)
		if err != nil || h.Serve(w, req, authn.Actor(req.Context())) != nil {
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer func() { cancel(); srv.Close() }()
	dial := func(origin, cookie string) (*websocket.Conn, error) {
		headers := http.Header{"Origin": {origin}}
		if cookie != "" {
			headers.Set("Cookie", "__Host-goish="+cookie)
		}
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/events/ws", &websocket.DialOptions{HTTPHeader: headers})
		return conn, err
	}
	if c, err := dial("https://other.test", token); err == nil {
		c.CloseNow()
		t.Fatal("foreign origin")
	}
	type frame struct {
		Event message
		Seq   string
	}
	read := func(c *websocket.Conn) message {
		var m frame
		if err := wsjson.Read(ctx, c, &m); err != nil {
			t.Fatal(err)
		}
		return m.Event
	}
	open := func(cookie string) *websocket.Conn {
		// Set the expected public origin for the local HTTP test server.
		c, err := dial(s.BaseURL(), cookie)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.CloseNow() })
		if read(c).Kind != "ready" {
			t.Fatal("ready")
		}
		return c
	}
	user, guest := open(token), open("")
	secret := testkit.Issue(t, s, a, "PRIVATE", service.CreateIssue{})
	next := func(c *websocket.Conn) message {
		for {
			m := read(c)
			if m.Kind == "issue" {
				return m
			}
		}
	}
	if m := next(user); m.Issue == nil || *m.Issue != secret.ID {
		t.Fatal("private")
	}
	if err := s.EndSession(ctx, a, session.ID); err != nil {
		t.Fatal(err)
	}
	visible := testkit.Issue(t, s, a, "OPEN", service.CreateIssue{})
	if m := next(guest); m.Issue == nil || *m.Issue != visible.ID {
		t.Fatal("guest")
	}
	for {
		var m frame
		if err := wsjson.Read(ctx, user, &m); err != nil {
			if ctx.Err() != nil {
				t.Fatal(err)
			}
			break
		}
		if m.Event.Issue != nil {
			t.Fatal("revoked")
		}
	}
}
