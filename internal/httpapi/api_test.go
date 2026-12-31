package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/files"
	"go.akarpov.ru/goish/internal/live"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testkit.Clean()
	os.Exit(code)
}

type server struct {
	t   *testing.T
	svc *service.Service
	url string
}

func serve(t *testing.T) server {
	t.Helper()
	svc := testkit.Service(t)
	store, err := files.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	auth := authn.New(svc, nil, 100000)
	api := New(svc, auth, store, live.NewHub(svc, log), codex.NewAdmin(codex.NewClient("", ""), svc), log)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.ServeHTTP(w, r.WithContext(authn.WithRequest(r.Context(), "test", auth.ClientIP(r))))
	}))
	t.Cleanup(s.Close)
	return server{t, svc, s.URL + "/api/v1"}
}

type answer struct {
	status int
	etag   string
	body   map[string]any
	header http.Header
}

func (s server) do(token, method, path string, body any, headers ...string) answer {
	s.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		if text, ok := body.(string); ok {
			b = []byte(text)
		}
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, s.url+path, r)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	out := answer{status: res.StatusCode, etag: res.Header.Get("ETag"), header: res.Header}
	_ = json.NewDecoder(res.Body).Decode(&out.body)
	return out
}

func (a answer) code() string {
	e, _ := a.body["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

func (s server) token(a *service.Actor, projects []string, scopes ...string) string {
	s.t.Helper()
	v, err := s.svc.CreateToken(s.t.Context(), a, service.TokenInput{Name: "t", Kind: "api", Scopes: scopes, Projects: projects})
	if err != nil {
		s.t.Fatal(err)
	}
	return v.Secret
}

func TestT58Scenario(t *testing.T) {
	s := serve(t)
	a := testkit.User(t, s.svc, "owner")
	testkit.Project(t, s.svc, a, "AEGO", false)
	tok := s.token(a, []string{"AEGO"}, service.AllScopes...)
	want := func(r answer, status int) answer {
		t.Helper()
		if r.status != status {
			t.Fatalf("status %d, want %d: %v", r.status, status, r.body)
		}
		return r
	}
	key := uuid.NewString()
	r := want(s.do(tok, "POST", "/projects/AEGO/reports", map[string]any{"text": "Sprites disappear"}, "Idempotency-Key", key), 201)
	if again := want(s.do(tok, "POST", "/projects/AEGO/reports", map[string]any{"text": "Sprites disappear"}, "Idempotency-Key", key), 201); again.body["key"] != r.body["key"] {
		t.Fatal("a repeated report made another issue")
	}
	want(s.do(tok, "POST", "/projects/AEGO/reports", map[string]any{"text": "other"}, "Idempotency-Key", key), 409)
	i := want(s.do(tok, "POST", "/projects/AEGO/issues", map[string]any{"title": "Fix"}), 201)
	ref := "/issues/" + i.body["key"].(string)
	want(s.do(tok, "PATCH", ref, map[string]any{"body": "x"}), 428)
	i = want(s.do(tok, "PATCH", ref, map[string]any{"body": "text"}, "If-Match", i.etag), 200)
	if r := s.do(tok, "PATCH", ref, map[string]any{"body": "late"}, "If-Match", `"1"`); r.status != 412 || r.code() != "stale_version" {
		t.Fatal(r)
	}
	if r := s.do(tok, "PATCH", ref, map[string]any{"priority": "urgent"}, "If-Match", i.etag); r.status != 422 {
		t.Fatal("PATCH must not change the priority", r)
	}
	i = want(s.do(tok, "PUT", ref+"/priority", map[string]any{"priority": "high", "reason": "release"}, "If-Match", i.etag), 200)
	want(s.do(tok, "PUT", ref+"/estimate", map[string]any{"scope": "delivery", "min_minutes": 300, "likely_minutes": 180, "max_minutes": 120, "confidence": "low", "reason": "x"}, "If-Match", i.etag), 422)
	i = want(s.do(tok, "PUT", ref+"/estimate", map[string]any{"scope": "delivery", "min_minutes": 120, "likely_minutes": 180, "max_minutes": 300, "confidence": "low", "reason": "x"}, "If-Match", i.etag), 200)
	c := want(s.do(tok, "POST", ref+"/checklist", map[string]any{"items": []string{"check"}}), 201)
	item := c.body["items"].([]any)[0].(map[string]any)["id"].(string)
	want(s.do(tok, "PATCH", "/checklist/"+item, map[string]any{"done": true}), 200)
	want(s.do(tok, "POST", ref+"/comments", map[string]any{"body": "hello"}), 201)
	m := want(s.do(tok, "POST", ref+"/move", map[string]any{"group": "in_progress"}, "If-Match", i.etag), 200)
	if m.body["group"] != "in_progress" || m.etag == "" {
		t.Fatal(m)
	}
	d := want(s.do(tok, "GET", ref, nil), 200)
	if d.etag != m.etag || d.body["key"] == nil || d.body["checklist_done"].(float64) != 1 || d.body["estimate"].(map[string]any)["likely_minutes"].(float64) != 180 {
		t.Fatalf("%v", d.body)
	}
	for _, path := range []string{"/me", "/projects", "/projects/AEGO", "/projects/AEGO/board", "/me/board", "/me/tasks", ref + "/activity", ref + "/links", ref + "/tree", ref + "/analysis", "/triage", "/search?q=fix", "/resolve?q=AEGO-1", "/ideas", "/notifications", "/views", "/projects/AEGO/roadmap", "/projects/AEGO/git", "/openapi.json"} {
		want(s.do(tok, "GET", path, nil), 200)
	}
	for _, path := range []string{"/issues/AEGO-99", "/issues/TERN-1", "/nothing", "/releases/x"} {
		want(s.do(tok, "GET", path, nil), 404)
	}
	want(s.do(tok, "POST", "/projects/AEGO/issues", "{"), 400)
	want(s.do("", "POST", "/projects/AEGO/issues", map[string]any{"title": "x"}), 401)
	want(s.do("goish_api_wrong", "GET", "/me", nil), 401)
	want(s.do(tok, "GET", "/me/tokens", nil), 403)
	if r := s.do(tok, "GET", "/issues/AEGO-99", nil, "Accept-Language", "ru"); r.header.Get("Cache-Control") != "private, no-store" {
		t.Fatal(r.header)
	}
}

func TestScopesOverREST(t *testing.T) {
	s := serve(t)
	a := testkit.User(t, s.svc, "owner")
	testkit.Project(t, s.svc, a, "AEGO", false)
	i := testkit.Issue(t, s.svc, a, "AEGO", service.CreateIssue{})
	read := s.token(a, []string{"AEGO"}, "issues:read")
	for path, body := range map[string]any{"/comments": map[string]any{"body": "x"}, "/checklist": map[string]any{"items": []string{"x"}}, "/links": map[string]any{"kind": "related", "target": "AEGO-1"}, "/analysis/rerun": nil} {
		if r := s.do(read, "POST", "/issues/"+i.Key+path, body); r.status != 403 {
			t.Errorf("%s: %d", path, r.status)
		}
	}
	for _, path := range []string{"/projects", "/ideas", "/me/board", "/triage", "/notifications"} {
		if r := s.do(read, "GET", path, nil); r.status != 403 {
			t.Errorf("%s: %d", path, r.status)
		}
	}
}

func TestUploads(t *testing.T) {
	s := serve(t)
	a, b := testkit.User(t, s.svc, "owner"), testkit.User(t, s.svc, "other")
	testkit.Project(t, s.svc, a, "AEGO", false)
	mine, theirs := s.token(a, []string{"AEGO"}, service.AllScopes...), s.token(b, nil, service.AllScopes...)
	send := func(name, text string) (int, map[string]any) {
		var buf bytes.Buffer
		m := multipart.NewWriter(&buf)
		w, _ := m.CreateFormFile("file", name)
		_, _ = io.WriteString(w, text)
		m.Close()
		req, _ := http.NewRequest(http.MethodPost, s.url+"/files", &buf)
		req.Header.Set("Content-Type", m.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+mine)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out := map[string]any{}
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	if code, _ := send("x.html", "<script>"); code != 415 {
		t.Fatal(code)
	}
	code, f := send("trace.log", "<script>alert(1)</script>")
	if code != 201 {
		t.Fatal(code, f)
	}
	id := f["id"].(string)
	if r := s.do(theirs, "GET", "/files/"+id, nil); r.status != 404 {
		t.Fatal("a free upload is visible to others")
	}
	r := s.do(mine, "POST", "/projects/AEGO/issues", map[string]any{"title": "x", "files": []string{id}})
	if r.status != 201 {
		t.Fatal(r)
	}
	if r := s.do(theirs, "POST", "/ideas", map[string]any{"title": "steal", "files": []string{id}}); r.status != 422 {
		t.Fatal("a foreign file was attached")
	}
	got := s.do(mine, "GET", "/files/"+id, nil)
	if got.status != 200 || !strings.HasPrefix(got.header.Get("Content-Disposition"), "attachment") || got.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(got.header)
	}
	if r := s.do(theirs, "GET", "/files/"+id, nil); r.status != 404 {
		t.Fatal("a file of a closed project leaked")
	}
}

// TestContract fails when somebody changes routes without go generate.
func TestContract(t *testing.T) {
	cmd := exec.Command("git", "-C", "../..", "rev-parse", "--is-inside-work-tree")
	if cmd.Run() != nil {
		t.Skip("not a checkout")
	}
	api := New(service.New(nil, testkit.Options(), nil, nil), authn.New(service.New(nil, testkit.Options(), nil, nil), nil, 1), nil, nil, nil, nil)
	doc, _ := api.Contract()
	file, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for path := range doc["paths"].(object) {
		if !strings.Contains(string(file), "\n  "+path+":\n") {
			t.Errorf("%s is missing in api/openapi.yaml, run go generate ./...", path)
		}
	}
}
