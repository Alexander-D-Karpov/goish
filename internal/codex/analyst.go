package codex

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// profile denies everything a text analysis does not need: files, network, shell and tools.
const profile = `# written by goish at every start
approval_policy = "never"
default_permissions = "goish"
web_search = "disabled"
cli_auth_credentials_store = "file"
project_doc_max_bytes = 0
check_for_update_on_startup = false

[history]
persistence = "none"

[analytics]
enabled = false

[permissions.goish.filesystem]
":root" = "deny"
":minimal" = "read"

[permissions.goish.network]
enabled = false

[features]
`

// features lists abilities that must stay off even if a new version turns them on.
var features = []string{"shell_tool", "unified_exec", "apps", "browser_use", "browser_use_external", "computer_use", "image_generation", "hooks", "plugins", "multi_agent", "memories", "tool_suggest", "remote_control", "skill_mcp_dependency_install", "code_mode_host"}

type turn struct {
	thread string
	text   string
	usage  struct{ in, out int32 }
	tool   bool
	done   chan error
}

// Analyst owns the app-server process; nothing else in the container can reach it.
type Analyst struct {
	bin, home, work string
	log             *slog.Logger
	mu              sync.Mutex
	c               *conn
	version         string
	turns           map[string]*turn
	login           *Login
	slots           chan struct{}
}

func NewAnalyst(bin, dir string, parallel int, log *slog.Logger) (*Analyst, error) {
	a := &Analyst{bin: bin, home: filepath.Join(dir, "codex"), work: filepath.Join(dir, "empty"), log: log, turns: map[string]*turn{}, slots: make(chan struct{}, parallel)}
	for _, d := range []string{a.home, a.work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	var b strings.Builder
	b.WriteString(profile)
	for _, f := range features {
		b.WriteString(f + " = false\n")
	}
	return a, os.WriteFile(filepath.Join(a.home, "config.toml"), []byte(b.String()), 0o600)
}

// ensure starts Codex when it is not running and repeats the handshake.
func (a *Analyst) ensure(ctx context.Context) (*conn, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.c != nil {
		select {
		case <-a.c.done:
			a.c = nil
		default:
			return a.c, nil
		}
	}
	env := []string{"CODEX_HOME=" + a.home, "HOME=" + a.home, "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8"}
	for _, name := range []string{"HTTPS_PROXY", "NO_PROXY", "SSL_CERT_FILE"} {
		if v := os.Getenv(name); v != "" {
			env = append(env, name+"="+v)
		}
	}
	c, err := start(context.WithoutCancel(ctx), a.bin, env, a.work, a.event)
	if err != nil {
		return nil, errGone
	}
	hello, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var info struct {
		UserAgent string `json:"userAgent"`
	}
	if err := c.call(hello, "initialize", map[string]any{"clientInfo": map[string]string{"name": "goish", "title": "goish", "version": "1"}}, &info); err != nil {
		c.stop()
		return nil, errGone
	}
	if err := c.send(frame{Method: "initialized"}); err != nil {
		return nil, errGone
	}
	a.c, a.version = c, version(info.UserAgent)
	return c, nil
}

func version(agent string) string {
	_, rest, ok := strings.Cut(agent, "/")
	if !ok {
		return ""
	}
	return strings.Fields(rest + " ")[0]
}

func (a *Analyst) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.c != nil {
		a.c.stop()
	}
}

func (a *Analyst) event(method string, params json.RawMessage) {
	var p struct {
		ThreadID string  `json:"threadId"`
		LoginID  *string `json:"loginId"`
		Success  bool    `json:"success"`
		Error    any     `json:"error"`
		Item     struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
		Usage struct {
			Total struct {
				In  int64 `json:"inputTokens"`
				Out int64 `json:"outputTokens"`
			} `json:"total"`
		} `json:"tokenUsage"`
		Turn struct {
			Status string `json:"status"`
			Error  *struct {
				Message string          `json:"message"`
				Info    json.RawMessage `json:"codexErrorInfo"`
			} `json:"error"`
		} `json:"turn"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if method == "account/login/completed" {
		a.loginDone(p.LoginID, p.Success)
		return
	}
	t := a.turns[p.ThreadID]
	if t == nil {
		return
	}
	switch method {
	case "item/completed":
		switch p.Item.Type {
		case "agentMessage":
			t.text = p.Item.Text
		case "commandExecution", "fileChange", "mcpToolCall", "webSearch", "dynamicToolCall":
			t.tool = true
		}
	case "thread/tokenUsage/updated":
		t.usage.in, t.usage.out = int32(p.Usage.Total.In), int32(p.Usage.Total.Out)
	case "turn/completed":
		delete(a.turns, p.ThreadID)
		var err error
		if p.Turn.Status != "completed" {
			err = &Problem{Code: Failed, Text: "Codex stopped before the answer"}
			if p.Turn.Error != nil {
				err = problem(p.Turn.Error.Info)
			}
		}
		t.done <- err
	}
}

// problem maps provider errors to a closed list, so their text never leaves the container.
func problem(info json.RawMessage) *Problem {
	s := string(info)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(s, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("unauthorized"):
		return &Problem{Code: SignedOut, Text: "Codex needs a new sign-in"}
	case has("usageLimitExceeded", "SpendLimitExceeded", "sessionBudgetExceeded"):
		return &Problem{Code: Quota, Text: "The Codex limit is used up", Retry: 1800}
	case has("rateLimitExceeded", "serverOverloaded", "flexUnavailable", "policyCapacityUnavailable"):
		return &Problem{Code: Busy, Text: "Codex is overloaded", Retry: 60}
	case has("modelNotFound"):
		return &Problem{Code: BadModel, Text: "The chosen model is not available"}
	case has("Policy", "Denial", "Denied"):
		return &Problem{Code: Refused, Text: "Codex refused this text"}
	case has("httpConnectionFailed", "responseStream"):
		return &Problem{Code: Offline, Text: "Codex has no connection to the provider", Retry: 60}
	}
	return &Problem{Code: Failed, Text: "Codex could not finish the request"}
}

func (a *Analyst) Run(ctx context.Context, r Request) (Result, error) {
	var out Result
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	default:
		return out, &Problem{Code: Busy, Text: "All Codex slots are taken", Retry: 10}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(min(max(r.Seconds, 10), 300))*time.Second)
	defer cancel()
	c, err := a.ensure(ctx)
	if err != nil {
		return out, err
	}
	var started struct {
		Model  string `json:"model"`
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	params := map[string]any{"cwd": a.work, "ephemeral": true, "approvalPolicy": "never", "baseInstructions": r.Instructions}
	if r.Model != "" {
		params["model"] = r.Model
	}
	if err := c.call(ctx, "thread/start", params, &started); err != nil {
		return out, a.clean(err)
	}
	t := &turn{thread: started.Thread.ID, done: make(chan error, 1)}
	a.mu.Lock()
	a.turns[t.thread] = t
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.turns, t.thread)
		a.mu.Unlock()
	}()
	input := []any{map[string]any{"type": "text", "text": r.Prompt}}
	for _, url := range r.Images {
		if !strings.HasPrefix(url, "data:image/") {
			return out, &Problem{Code: Invalid, Text: "Invalid image"}
		}
		input = append(input, map[string]any{"type": "image", "url": url})
	}
	begin := map[string]any{"threadId": t.thread, "input": input, "outputSchema": r.Schema}
	if r.Effort != "" {
		begin["effort"] = r.Effort
	}
	var begun struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := c.call(ctx, "turn/start", begin, &begun); err != nil {
		return out, a.clean(err)
	}
	select {
	case err = <-t.done:
	case <-c.done:
		err = errGone
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = c.call(stop, "turn/interrupt", map[string]any{"threadId": t.thread, "turnId": begun.Turn.ID}, nil)
		err = &Problem{Code: Timeout, Text: "Codex did not answer in time"}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out.Model, out.TokensIn, out.TokensOut = started.Model, t.usage.in, t.usage.out
	switch {
	case err != nil:
		return out, err
	case t.tool:
		return out, &Problem{Code: Refused, Text: "Codex tried to use a tool"}
	case !json.Valid([]byte(t.text)):
		return out, &Problem{Code: Invalid, Text: "The answer is not valid JSON"}
	}
	out.Output = json.RawMessage(t.text)
	return out, nil
}

func (a *Analyst) clean(err error) error {
	var bad *rpcError
	if errors.As(err, &bad) {
		a.log.Warn("codex rejected a request")
		return &Problem{Code: Failed, Text: "Codex rejected the request"}
	}
	return err
}

func (a *Analyst) Status(ctx context.Context) Status {
	s := Status{Running: len(a.slots), Models: []Model{}, Limits: []Window{}}
	c, err := a.ensure(ctx)
	if err != nil {
		s.Error = "Codex is not running"
		return s
	}
	s.Online, s.Version = true, a.version
	var acc struct {
		Account *struct {
			Type  string  `json:"type"`
			Email *string `json:"email"`
			Plan  string  `json:"planType"`
		} `json:"account"`
	}
	if err := c.call(ctx, "account/read", map[string]any{"refreshToken": false}, &acc); err != nil || acc.Account == nil {
		return s
	}
	s.Connected, s.Method, s.Plan = true, acc.Account.Type, acc.Account.Plan
	if acc.Account.Email != nil {
		s.Account = mask(*acc.Account.Email)
	}
	a.readLimits(ctx, c, &s)
	a.readModels(ctx, c, &s)
	return s
}

func (a *Analyst) readLimits(ctx context.Context, c *conn, s *Status) {
	type window struct {
		Used    int    `json:"usedPercent"`
		Minutes *int64 `json:"windowDurationMins"`
		Resets  *int64 `json:"resetsAt"`
	}
	var l struct {
		Limits struct {
			Primary   *window `json:"primary"`
			Secondary *window `json:"secondary"`
		} `json:"rateLimits"`
	}
	if c.call(ctx, "account/rateLimits/read", nil, &l) != nil {
		return
	}
	for _, w := range []*window{l.Limits.Primary, l.Limits.Secondary} {
		if w == nil {
			continue
		}
		v := Window{Used: w.Used}
		if w.Minutes != nil {
			v.Minutes = *w.Minutes
		}
		if w.Resets != nil {
			t := time.Unix(*w.Resets, 0).UTC()
			v.ResetsAt = &t
		}
		s.Limits = append(s.Limits, v)
	}
}

func (a *Analyst) readModels(ctx context.Context, c *conn, s *Status) {
	var m struct {
		Data []struct {
			ID      string `json:"model"`
			Name    string `json:"displayName"`
			Default bool   `json:"isDefault"`
			Hidden  bool   `json:"hidden"`
			Efforts []struct {
				Name string `json:"reasoningEffort"`
			} `json:"supportedReasoningEfforts"`
		} `json:"data"`
	}
	if c.call(ctx, "model/list", map[string]any{}, &m) != nil {
		return
	}
	for _, d := range m.Data {
		if d.Hidden {
			continue
		}
		v := Model{ID: d.ID, Name: d.Name, Default: d.Default, Efforts: []string{}}
		for _, e := range d.Efforts {
			v.Efforts = append(v.Efforts, e.Name)
		}
		s.Models = append(s.Models, v)
	}
}

func mask(email string) string {
	name, host, ok := strings.Cut(email, "@")
	if !ok || name == "" {
		return "•••"
	}
	return name[:1] + "•••@" + host
}

// StartLogin allows one attempt at a time and accepts only the provider's own page.
func (a *Analyst) StartLogin(ctx context.Context) (Login, error) {
	c, err := a.ensure(ctx)
	if err != nil {
		return Login{}, err
	}
	a.mu.Lock()
	busy := a.login != nil && a.login.State == "waiting"
	a.mu.Unlock()
	if busy {
		return Login{}, &Problem{Code: Busy, Text: "Another sign-in is already open"}
	}
	var r struct {
		ID   string `json:"loginId"`
		URL  string `json:"verificationUrl"`
		Code string `json:"userCode"`
	}
	if err := c.call(ctx, "account/login/start", map[string]string{"type": "chatgptDeviceCode"}, &r); err != nil {
		return Login{}, &Problem{Code: Failed, Text: "The sign-in by code is not available for this account"}
	}
	if !official(r.URL) {
		_ = c.call(ctx, "account/login/cancel", map[string]string{"loginId": r.ID}, nil)
		return Login{}, &Problem{Code: Refused, Text: "Codex returned an unknown sign-in page"}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.login = &Login{ID: r.ID, URL: r.URL, Code: r.Code, State: "waiting"}
	return *a.login, nil
}

func official(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	for _, h := range []string{"openai.com", "chatgpt.com"} {
		if u.Hostname() == h || strings.HasSuffix(u.Hostname(), "."+h) {
			return true
		}
	}
	return false
}

// loginDone ignores late events of cancelled attempts; the caller holds the lock.
func (a *Analyst) loginDone(id *string, ok bool) {
	if a.login == nil || id == nil || *id != a.login.ID || a.login.State != "waiting" {
		return
	}
	a.login.State = "done"
	if !ok {
		a.login.State, a.login.Error = "failed", "The sign-in was not completed"
	}
	a.login.URL, a.login.Code = "", ""
}

func (a *Analyst) LoginState(id string) (Login, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.login == nil || a.login.ID != id {
		return Login{}, &Problem{Code: "not_found", Text: "This sign-in attempt is over"}
	}
	return *a.login, nil
}

func (a *Analyst) CancelLogin(ctx context.Context, id string) error {
	a.mu.Lock()
	if a.login == nil || a.login.ID != id {
		a.mu.Unlock()
		return nil
	}
	done := a.login.State == "done"
	a.login.State, a.login.URL, a.login.Code = "cancelled", "", ""
	a.mu.Unlock()
	c, err := a.ensure(ctx)
	if err != nil {
		return err
	}
	_ = c.call(ctx, "account/login/cancel", map[string]string{"loginId": id}, nil)
	if done {
		return a.Logout(ctx)
	}
	return nil
}

func (a *Analyst) Key(ctx context.Context, key string) error {
	c, err := a.ensure(ctx)
	if err != nil {
		return err
	}
	if err := c.call(ctx, "account/login/start", map[string]string{"type": "apiKey", "apiKey": key}, nil); err != nil {
		return &Problem{Code: Failed, Text: "The key was not accepted"}
	}
	return nil
}

func (a *Analyst) Logout(ctx context.Context) error {
	c, err := a.ensure(ctx)
	if err != nil {
		return err
	}
	if err := c.call(ctx, "account/logout", nil, nil); err != nil {
		return a.clean(err)
	}
	return nil
}
