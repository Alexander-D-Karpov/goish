package codex

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

// Admin connects the account of the instance; only an administrator with a fresh sign-in gets here.
type Admin struct {
	client *Client
	svc    *service.Service
	mu     sync.Mutex
	owners map[string]uuid.UUID
}

func NewAdmin(c *Client, s *service.Service) *Admin {
	return &Admin{client: c, svc: s, owners: map[string]uuid.UUID{}}
}

func (m *Admin) Client() *Client { return m.client }

type Overview struct {
	Status
	Settings service.CodexSettings `json:"settings"`
	Queued   int64                 `json:"queued"`
	Working  int64                 `json:"working"`
	Waiting  int64                 `json:"paused"`
	Broken   int64                 `json:"failed"`
	Runs     int64                 `json:"runs_today"`
	Tokens   int64                 `json:"tokens_today"`
}

func (m *Admin) Overview(ctx context.Context, a *service.Actor) (Overview, error) {
	var o Overview
	if err := m.svc.Admin(a, false); err != nil {
		return o, err
	}
	s, err := m.Sync(ctx)
	if err != nil {
		return o, err
	}
	o.Status = s
	if o.Settings, err = m.svc.CodexSettings(ctx); err != nil {
		return o, err
	}
	g, err := m.svc.Queries().Gauges(ctx)
	if err != nil {
		return o, err
	}
	o.Queued, o.Working, o.Waiting, o.Broken = g.Queued, g.Running, g.Paused, g.Failed
	u, err := m.svc.Queries().SpentToday(ctx, nil)
	o.Runs, o.Tokens = u.Runs, u.Tokens
	return o, err
}

// Sync copies the real sign-in state into settings, so the queue stops or resumes by itself.
func (m *Admin) Sync(ctx context.Context) (Status, error) {
	s := m.client.Status(ctx)
	old, err := m.svc.CodexSettings(ctx)
	if err != nil || old.Connected == s.Connected || (!s.Online && !old.Connected) {
		return s, err
	}
	now := time.Now().UTC()
	_, err = m.svc.ChangeCodex(ctx, &service.Actor{Source: domain.SourceSystem}, "", func(c *service.CodexSettings) {
		c.Connected, c.CheckedAt, c.LastError = s.Connected, &now, s.Error
	})
	return s, err
}

func outward(err error) error {
	if err == nil {
		return nil
	}
	p := AsProblem(err)
	return &domain.Error{Code: "codex_" + p.Code, Status: 503, Message: p.Text, Retryable: p.Retry > 0}
}

func (m *Admin) StartLogin(ctx context.Context, a *service.Actor) (Login, error) {
	if err := m.svc.Admin(a, true); err != nil {
		return Login{}, err
	}
	l, err := m.client.StartLogin(ctx)
	if err != nil {
		return l, outward(err)
	}
	m.mu.Lock()
	m.owners = map[string]uuid.UUID{l.ID: a.User.ID}
	m.mu.Unlock()
	return l, nil
}

func (m *Admin) own(a *service.Actor, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if owner, ok := m.owners[id]; !ok || owner != a.User.ID {
		return domain.ErrNotFound
	}
	return nil
}

// LoginState reports success only after Codex itself confirms the account.
func (m *Admin) LoginState(ctx context.Context, a *service.Actor, id string) (Login, error) {
	if err := m.svc.Admin(a, false); err != nil {
		return Login{}, err
	}
	if err := m.own(a, id); err != nil {
		return Login{}, err
	}
	l, err := m.client.LoginState(ctx, url.PathEscape(id))
	if err != nil || l.State != "done" {
		return l, outward(err)
	}
	if s := m.client.Status(ctx); !s.Connected {
		return Login{ID: id, State: "failed", Error: "The sign-in was not completed"}, nil
	}
	m.mu.Lock()
	delete(m.owners, id)
	m.mu.Unlock()
	return l, m.renew(ctx, a, "login", true)
}

func (m *Admin) CancelLogin(ctx context.Context, a *service.Actor, id string) error {
	if err := m.svc.Admin(a, false); err != nil {
		return err
	}
	if err := m.own(a, id); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.owners, id)
	m.mu.Unlock()
	return outward(m.client.CancelLogin(ctx, url.PathEscape(id)))
}

func (m *Admin) renew(ctx context.Context, a *service.Actor, action string, connected bool) error {
	now := time.Now().UTC()
	_, err := m.svc.ChangeCodex(ctx, a, action, func(c *service.CodexSettings) {
		c.Generation++
		c.Connected, c.CheckedAt, c.LastError = connected, &now, ""
	})
	return err
}

func (m *Admin) Key(ctx context.Context, a *service.Actor, key string) error {
	if err := m.svc.Admin(a, true); err != nil {
		return err
	}
	if key = strings.TrimSpace(key); len(key) < 20 || len(key) > 400 {
		return domain.Invalid("key", "Paste the whole key")
	}
	if err := m.renew(ctx, a, "disconnect", false); err != nil {
		return err
	}
	if err := m.client.Key(ctx, key); err != nil {
		return outward(err)
	}
	return m.renew(ctx, a, "key", true)
}

func (m *Admin) Logout(ctx context.Context, a *service.Actor) error {
	if err := m.svc.Admin(a, true); err != nil {
		return err
	}
	if err := m.renew(ctx, a, "logout", false); err != nil {
		return err
	}
	return outward(m.client.Logout(ctx))
}

type Change struct {
	Paused      *bool   `json:"paused,omitempty"`
	Model       *string `json:"model,omitempty"`
	Effort      *string `json:"effort,omitempty"`
	DailyRuns   *int64  `json:"daily_runs,omitempty"`
	DailyTokens *int64  `json:"daily_tokens,omitempty"`
	ChatDirect  *bool   `json:"chat_creates_at_once,omitempty"`
}

func (m *Admin) Change(ctx context.Context, a *service.Actor, in Change) (service.CodexSettings, error) {
	if err := m.svc.Admin(a, false); err != nil {
		return service.CodexSettings{}, err
	}
	return m.svc.ChangeCodex(ctx, a, "settings", func(c *service.CodexSettings) {
		put(&c.Paused, in.Paused)
		put(&c.Model, in.Model)
		put(&c.Effort, in.Effort)
		put(&c.DailyRuns, in.DailyRuns)
		put(&c.DailyTokens, in.DailyTokens)
		put(&c.ChatDirect, in.ChatDirect)
	})
}

func put[T any](dst *T, v *T) {
	if v != nil {
		*dst = *v
	}
}

type TestResult struct {
	Answer  string `json:"answer"`
	Model   string `json:"model"`
	Tokens  int32  `json:"tokens"`
	Seconds int    `json:"seconds"`
}

// Test spends a little of the limit on a made-up text.
func (m *Admin) Test(ctx context.Context, a *service.Actor) (TestResult, error) {
	if err := m.svc.Admin(a, true); err != nil {
		return TestResult{}, err
	}
	c, err := m.svc.CodexSettings(ctx)
	if err != nil {
		return TestResult{}, err
	}
	at := time.Now()
	r, err := m.client.Run(ctx, Request{Instructions: "Answer with JSON only.", Prompt: "Write a five word title for this made-up report: the export button does nothing.", Model: c.Model, Effort: c.Effort, Seconds: 90,
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["title"],"properties":{"title":{"type":"string"}}}`)})
	if err != nil {
		return TestResult{}, outward(err)
	}
	var out struct{ Title string }
	_ = json.Unmarshal(r.Output, &out)
	return TestResult{out.Title, r.Model, r.TokensIn + r.TokensOut, int(time.Since(at).Seconds())}, nil
}
