package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testkit.Clean()
	os.Exit(code)
}

func serve(t *testing.T) (*service.Service, string) {
	t.Helper()
	svc := testkit.Service(t)
	s := New(svc, authn.New(svc, nil, 100000), slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	mux.Handle("/mcp", s.Handler())
	s.Metadata(mux)
	h := httptest.NewServer(mux)
	t.Cleanup(h.Close)
	return svc, h.URL
}

func token(t *testing.T, svc *service.Service, a *service.Actor, projects []string, scopes ...string) string {
	t.Helper()
	v, err := svc.CreateToken(t.Context(), a, service.TokenInput{Name: "agent", Kind: "mcp", Scopes: scopes, Projects: projects})
	if err != nil {
		t.Fatal(err)
	}
	return v.Secret
}

func connect(t *testing.T, base, tok string) *mcp.ClientSession {
	t.Helper()
	c, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: base + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

type session interface {
	CallTool(context.Context, *mcp.CallToolParams) (*mcp.CallToolResult, error)
}

func call(t *testing.T, c session, name string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	r, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(r.Content[0].(*mcp.TextContent).Text), &out); err != nil {
		t.Fatal(err)
	}
	if !r.IsError {
		checkOutput(t, name, out)
	}
	return out, !r.IsError
}

// checkOutput proves that every answer follows the schema agents were promised.
func checkOutput(t *testing.T, name string, out map[string]any) {
	t.Helper()
	for _, tl := range registry() {
		if tl.def.Name != name {
			continue
		}
		s, err := tl.def.OutputSchema.(*jsonschema.Schema).Resolve(nil)
		if err != nil {
			t.Fatal(name, err)
		}
		if err := s.Validate(out); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestT30T32Agent(t *testing.T) {
	svc, base := serve(t)
	a := testkit.User(t, svc, "owner")
	testkit.Project(t, svc, a, "AEGO", false)
	testkit.Issue(t, svc, a, "AEGO", service.CreateIssue{Title: "Bug", Type: "bug", Group: "todo"})
	c := connect(t, base, token(t, svc, a, []string{"AEGO"}, service.AllScopes...))
	var schemas []*mcp.Tool
	for tl, err := range c.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		schemas = append(schemas, tl)
	}
	if len(schemas) != len(registry()) {
		t.Fatalf("%d tools", len(schemas))
	}
	id := uuid.NewString()
	got, ok := call(t, c, "claim_next_issue", map[string]any{"project": "AEGO", "request_id": id})
	item, _ := got["item"].(map[string]any)
	if !ok || item["key"] != "AEGO-1" {
		t.Fatal(got)
	}
	if again, _ := call(t, c, "claim_next_issue", map[string]any{"project": "AEGO", "request_id": id}); again["item"].(map[string]any)["key"] != "AEGO-1" {
		t.Fatal(again)
	}
	if got, ok := call(t, c, "add_comment", map[string]any{"issue": "AEGO-1", "body": "looking", "request_id": uuid.NewString()}); !ok {
		t.Fatal(got)
	}
	d, _ := call(t, c, "get_issue", map[string]any{"issue": "AEGO-1"})
	move := map[string]any{"issue": "AEGO-1", "expected_version": d["version"], "group": "done", "resolution": "fixed", "request_id": uuid.NewString()}
	if got, ok := call(t, c, "move_issue", move); ok || got["error"].(map[string]any)["code"] != "invalid" {
		t.Fatal("a fix without verification must be refused", got)
	}
	move["verification"], move["request_id"] = "ran the tests", uuid.NewString()
	if got, ok := call(t, c, "move_issue", move); !ok {
		t.Fatal(got)
	}
	act, err := svc.Activity(t.Context(), a, "AEGO-1", 0, 10)
	if err != nil || act[0].Client != "agent" || act[0].Source != "mcp" {
		t.Fatal(act, err)
	}
	for _, name := range []string{"list_projects", "list_ideas", "get_my_plan", "list_triage"} {
		if got, ok := call(t, c, name, nil); !ok {
			t.Error(name, got)
		}
	}
	for _, name := range []string{"get_project", "get_board", "list_releases"} {
		if got, ok := call(t, c, name, map[string]any{"project": "AEGO"}); !ok {
			t.Error(name, got)
		}
	}
	for _, name := range []string{"get_issue_links", "get_issue_tree", "get_analysis", "list_comments"} {
		if got, ok := call(t, c, name, map[string]any{"issue": "AEGO-1"}); !ok {
			t.Error(name, got)
		}
	}
	if got, ok := call(t, c, "search_issues", map[string]any{"text": "Bug", "query": "state=all"}); !ok || len(got["items"].([]any)) != 1 {
		t.Error(got)
	}
	if got, ok := call(t, c, "add_comment", map[string]any{"issue": "AEGO-1", "body": "x"}); ok {
		t.Error("request_id must be required", got)
	}
}

func TestT31Registry(t *testing.T) {
	svc, base := serve(t)
	a := testkit.User(t, svc, "owner")
	testkit.Project(t, svc, a, "AEGO", false)
	testkit.Project(t, svc, a, "TERN", true)
	testkit.Issue(t, svc, a, "TERN", service.CreateIssue{})
	c := connect(t, base, token(t, svc, a, []string{"AEGO"}, "issues:read"))
	var names []string
	for tl, err := range c.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, tl.Name)
	}
	if slices.Contains(names, "create_issue") || !slices.Contains(names, "get_issue") {
		t.Fatal(names)
	}
	if _, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "create_issue", Arguments: map[string]any{"project": "AEGO", "title": "x", "request_id": uuid.NewString()}}); err == nil {
		t.Fatal("a tool outside the registry was called")
	}
	if got, ok := call(t, c, "get_issue", map[string]any{"issue": "TERN-1"}); ok {
		t.Fatal(got)
	}
	rest, err := svc.CreateToken(t.Context(), a, service.TokenInput{Name: "x", Kind: "api", Scopes: []string{"issues:read"}, AllProjects: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		token, origin string
		status        int
	}{{"", "", 401}, {rest.Secret, "", 401}, {"x", "https://evil.test", 403}} {
		r, _ := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader("{}"))
		r.Header.Set("Origin", row.origin)
		if row.origin == "" {
			r.Header.Del("Origin")
		}
		if row.token != "" {
			r.Header.Set("Authorization", "Bearer "+row.token)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != row.status || (row.status == 401 && !strings.Contains(res.Header.Get("WWW-Authenticate"), "oauth-protected-resource")) {
			t.Errorf("%+v: %d %s", row, res.StatusCode, res.Header.Get("WWW-Authenticate"))
		}
	}
}

func TestT46Stdio(t *testing.T) {
	svc, base := serve(t)
	a := testkit.User(t, svc, "owner")
	testkit.Project(t, svc, a, "AEGO", false)
	i := testkit.Issue(t, svc, a, "AEGO", service.CreateIssue{})
	here, there := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- Stdio(ctx, base, token(t, svc, a, []string{"AEGO"}, service.AllScopes...), there) }()
	c, err := mcp.NewClient(&mcp.Implementation{Name: "local", Version: "1"}, nil).Connect(ctx, here, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := call(t, c, "set_plan_item", map[string]any{"issue": i.Key, "planned": true, "request_id": uuid.NewString()}); !ok {
		t.Fatal(got)
	}
	batch := map[string]any{"items": []any{map[string]any{"issue": i.Key, "version": i.Version}}, "group": "todo"}
	p, ok := call(t, c, "preview_batch", batch)
	if !ok {
		t.Fatal(p)
	}
	apply := map[string]any{"confirmation_id": p["confirmation_id"], "request_id": uuid.NewString()}
	if got, ok := call(t, c, "apply_batch", apply); ok || got["error"].(map[string]any)["code"] != "confirm_required" {
		t.Fatal(got)
	}
	if err := svc.Confirm(t.Context(), a, uuid.MustParse(p["confirmation_id"].(string))); err != nil {
		t.Fatal(err)
	}
	if got, ok := call(t, c, "apply_batch", apply); !ok {
		t.Fatal(got)
	}
	cancel()
	<-ended
}

func TestCreateProjectDirectly(t *testing.T) {
	svc, base := serve(t)
	a := testkit.User(t, svc, "owner")
	if _, err := svc.Pool().Exec(t.Context(), "update users set is_admin=true where id=$1", a.User.ID); err != nil {
		t.Fatal(err)
	}
	a.User.IsAdmin = true
	testkit.Project(t, svc, a, "AEGO", false)
	args := map[string]any{"key": "C", "name": "Concord", "request_id": uuid.NewString()}
	restricted := connect(t, base, token(t, svc, a, []string{"AEGO"}, service.AllScopes...))
	if got, ok := call(t, restricted, "create_project", args); ok {
		t.Fatal("scoped token created a project", got)
	}
	v, err := svc.CreateToken(t.Context(), a, service.TokenInput{Name: "all", Kind: "mcp", AllProjects: true, Scopes: service.AllScopes})
	if err != nil {
		t.Fatal(err)
	}
	c := connect(t, base, v.Secret)
	for range 2 {
		got, ok := call(t, c, "create_project", args)
		if !ok || got["key"] != "C" || got["visibility"] != "private" {
			t.Fatal(got)
		}
	}
}

func TestVerifyRequestViaMCP(t *testing.T) {
	svc, base := serve(t)
	ctx := t.Context()
	user := testkit.User(t, svc, "owner")
	if _, err := svc.GrantAdmin(ctx, "github", "id-owner", ""); err != nil {
		t.Fatal(err)
	}
	user.User.IsAdmin = true
	testkit.Project(t, svc, user, "AEGO", false)
	policy, err := svc.Policy(ctx, user, "AEGO")
	if err != nil {
		t.Fatal(err)
	}
	policy.Policy.Mode = "auto"
	if _, err = svc.SetPolicy(ctx, user, "AEGO", policy.Policy); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex", "opencode", "claude"} {
		t.Run(name, func(t *testing.T) {
			tk, err := svc.CreateToken(ctx, user, service.TokenInput{Name: name, Kind: "mcp", Scopes: service.IssueRequestScopes(), Projects: []string{"AEGO"}})
			if err != nil {
				t.Fatal(err)
			}
			c := connect(t, base, tk.Secret)
			id := uuid.NewString()
			sent, ok := call(t, c, "request_issue", map[string]any{"project": "AEGO", "request_id": id, "text": "Test " + name})
			if !ok {
				t.Fatal(sent)
			}
			job, err := svc.StartChat(ctx, uuid.MustParse(sent["reply_id"].(string)))
			if err != nil {
				t.Fatal(err)
			}
			job.Settings.ChatDirect = false
			act := service.ChatAction{Kind: "create_issue", Project: "AEGO", Title: name, Type: "task", Body: "## DoD\nA reproducible result", Assignee: "owner", Priority: "normal", Labels: []string{"Documentation"}, Checklist: []string{"Check result"}, Estimate: &domain.Estimate{Min: 10, Likely: 20, Max: 40, Reason: "Test effort"}}
			if err = svc.FinishChat(ctx, job, service.ChatReply{Reply: "Ready", Actions: []service.ChatAction{act}}, 1, 1); err != nil {
				t.Fatal(err)
			}
			draft, ok := call(t, c, "get_issue_request", map[string]any{"request_id": id})
			if !ok || draft["can_confirm"] != true || draft["proposal"].(map[string]any)["title"] != name {
				t.Fatal(draft)
			}
			input := map[string]any{"request_id": uuid.NewString(), "original_request_id": id, "revision": draft["revision"], "verified": true}
			result, ok := call(t, c, "confirm_issue_request", input)
			if !ok || result["state"] != "created" {
				t.Fatal(result)
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			c = connect(t, base, tk.Secret)
			if again, ok := call(t, c, "confirm_issue_request", input); !ok || again["issue"] != result["issue"] {
				t.Fatal(again)
			}
			saved, ok := call(t, c, "get_issue", map[string]any{"issue": result["issue"]})
			if !ok || saved["title"] != name || saved["assignee"] != "owner" || saved["estimate"].(map[string]any)["likely_minutes"] != float64(20) {
				t.Fatal(saved)
			}
		})
	}
}
