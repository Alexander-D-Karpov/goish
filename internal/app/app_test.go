package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/config"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/i18n"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testkit.Clean()
	os.Exit(code)
}

type site struct {
	t                *testing.T
	app              *App
	url              string
	owner, guest     *service.Actor
	secret, csrf     string
	outside, outCSRF string
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T { t.Helper(); ok(t, err); return v }
}

func start(t *testing.T) *site {
	t.Helper()
	_, address := testkit.Database(t)
	srv := httptest.NewUnstartedServer(nil)
	cfg := config.Config{BaseURL: "http://" + srv.Listener.Addr().String(), DatabaseURL: address, DatabaseConns: 10, DataDir: t.TempDir(), SecretKey: []byte("0123456789012345678901234567890123456789"), Dev: true, GitURL: "https://git.test",
		ReportLimit: 50, CommentLimit: 50, RequestLimit: 100000, StorageLimit: 1 << 30, GitHub: config.Provider{ID: "id", Secret: "secret", Issuer: "https://github.com", Name: "GitHub"}, Gitea: config.Provider{ID: "id", Secret: "secret", Issuer: "https://git.test", Name: "Gitea"},
		Mail: config.Mail{SMTPHost: "mail.test", From: "goish@mail.test", Domain: "mail.test"}}
	a, err := Open(t.Context(), cfg, slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn})))
	ok(t, err)
	t.Cleanup(a.Close)
	h, err := a.Handler()
	ok(t, err)
	srv.Config.Handler = h
	srv.Start()
	t.Cleanup(srv.Close)
	s := &site{t: t, app: a, url: srv.URL, owner: testkit.User(t, a.Service, "owner"), guest: testkit.User(t, a.Service, "outsider")}
	must(a.Service.GrantAdmin(t.Context(), "github", "id-owner", ""))(t)
	s.owner.User.IsAdmin = true
	secret, row, err := a.Service.StartSession(t.Context(), *s.owner.User, "Test")
	ok(t, err)
	s.secret, s.csrf = secret, row.Csrf
	secret, row, err = a.Service.StartSession(t.Context(), *s.guest.User, "Test")
	ok(t, err)
	s.outside, s.outCSRF = secret, row.Csrf
	return s
}

var plain = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type page struct {
	status int
	body   string
	header http.Header
}

func (s *site) send(method, path, session string, body io.Reader, headers ...string) page {
	s.t.Helper()
	r := must(http.NewRequest(method, s.url+path, body))(s.t)
	if session != "" {
		r.AddCookie(&http.Cookie{Name: "goish", Value: session})
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	res := must(plain.Do(r))(s.t)
	defer res.Body.Close()
	return page{res.StatusCode, string(must(io.ReadAll(res.Body))(s.t)), res.Header}
}

func (s *site) get(path, session string, headers ...string) page {
	return s.send(http.MethodGet, path, session, nil, headers...)
}

func (s *site) form(path, session string, v url.Values, headers ...string) page {
	return s.send(http.MethodPost, path, session, strings.NewReader(v.Encode()), append([]string{"Content-Type", "application/x-www-form-urlencoded"}, headers...)...)
}

// fill brings issues into every state that a template can show.
func (s *site) fill() {
	t, svc, ctx := s.t, s.app.Service, context.Background()
	for _, p := range []service.CreateProject{{Key: "AEGO", Name: "Aego", Visibility: "public", PublicReports: true, PublicComments: true, TimeZone: "UTC", Description: "Text"}, {Key: "TERN", Name: "Secret plans", TimeZone: "UTC"}} {
		must(svc.CreateProject(ctx, s.owner, p))(t)
	}
	must(svc.ChangeCodex(ctx, s.owner, "", func(c *service.CodexSettings) { c.Connected = true }))(t)
	policy := must(svc.Policy(ctx, s.owner, "AEGO"))(t).Policy
	policy.Mode = "suggest"
	must(svc.SetPolicy(ctx, s.owner, "AEGO", policy))(t)
	label := must(svc.SaveLabel(ctx, s.owner, "AEGO", nil, "Editor", "blue"))(t)
	estimate := &domain.Estimate{Min: 60, Likely: 120, Max: 180, Confidence: "high", Reason: "Small fix"}
	bug := must(svc.CreateIssue(ctx, s.owner, "AEGO", service.CreateIssue{Type: "bug", Title: "Main bug", Body: "See AEGO-1 and <script>alert(1)</script>", Severity: "blocker", Priority: "urgent", Assignee: "owner", Estimate: estimate, DueOn: "2020-01-01", Checklist: []string{"One", "Two"}}))(t)
	must(svc.CreateIssue(ctx, s.owner, "TERN", service.CreateIssue{Title: "Hidden work"}))(t)
	report := must(svc.SubmitReport(ctx, s.guest, "AEGO", service.SubmitReport{Text: "Sprites vanish after a resize"}))(t)
	must(svc.SubmitReport(ctx, s.guest, "AEGO", service.SubmitReport{Text: "https://a.test https://b.test https://c.test https://d.test https://e.test"}))(t)
	must(svc.RerunAnalysis(ctx, s.owner, report.Key))(t)
	var analysis string
	ok(t, svc.Pool().QueryRow(ctx, `select a.id from analyses a join issues i on i.id = a.issue_id where i.number = 3 or i.title like 'Sprites%' limit 1`).Scan(&analysis))
	task := must(svc.StartAnalysis(ctx, uuid.MustParse(analysis)))(t)
	ok(t, svc.FinishAnalysis(ctx, task.Analysis.ID, service.Outcome{State: "ready", SHA: strings.Repeat("a", 40), Draft: &domain.Draft{Format: 1, Title: "Sprites vanish", Type: "bug", Summary: "Summary.", Priority: "high", PriorityReason: "Broken", Severity: "major", CodeStatus: "reviewed", Estimate: estimate,
		Links: []domain.DraftLink{{Key: bug.Key, Relation: "duplicate", Reason: "same"}}, Questions: []string{"Which version?"}}, Note: &domain.CodeNote{Summary: "Look here", Evidence: []domain.Evidence{{Path: "a.go", Start: 1, End: 2, Note: "here"}}}}))
	must(svc.TriageIssue(ctx, s.owner, report.Key, service.TriageInput{Action: "ask", Version: must(svc.Issue(ctx, s.owner, report.Key))(t).Version, Note: "Which version?"}))(t)
	c := must(svc.AddComment(ctx, s.guest, bug.Key, service.AddComment{Body: "@owner look"}))(t)
	ok(t, svc.Complain(ctx, s.guest, service.Complaint{Issue: bug.Key, Comment: &c.ID, Reason: "rude"}))
	d := must(svc.Issue(ctx, s.owner, bug.Key))(t)
	name := "1.0"
	r := must(svc.CreateRelease(ctx, s.owner, "AEGO", service.ReleaseInput{Name: &name}))(t)
	must(svc.UpdateIssue(ctx, s.owner, bug.Key, service.UpdateIssue{Version: d.Version, Labels: &[]uuid.UUID{label.ID}, Release: domain.Some(r.ID)}))(t)
	epic := must(svc.CreateIssue(ctx, s.owner, "AEGO", service.CreateIssue{Type: "epic", Title: "Epic"}))(t)
	ok(t, svc.SaveEpic(ctx, s.owner, epic.Key, service.EpicInput{Goal: "Goal", Scope: "Scope", DoneWhen: "Done", StartsOn: "2026-01-01", EndsOn: "2026-02-01"}))
	story := must(svc.CreateIssue(ctx, s.owner, "AEGO", service.CreateIssue{Type: "story", Title: "Story", Parent: epic.Key}))(t)
	must(svc.AddCriterion(ctx, s.owner, story.Key, "It works"))(t)
	must(svc.RequestPlan(ctx, s.owner, epic.Key, "hint"))(t)
	plan := must(svc.StartPlan(ctx, epic.ID))(t)
	ok(t, svc.FinishPlan(ctx, plan, &service.PlanJob{Summary: "Plan", Questions: []string{"Why?"}, Items: []service.TreeNode{{Ref: "a", Type: "story", Title: "A"}, {Ref: "b", Parent: "a", Type: "task", Title: "B", Estimate: estimate}}}, nil, ""))
	sent := must(svc.Say(ctx, s.owner, service.ChatInput{Text: "add <b>two</b>"}))(t)
	ok(t, svc.FinishChat(ctx, must(svc.StartChat(ctx, sent.Reply))(t), service.ChatReply{Reply: "done", Actions: []service.ChatAction{{Kind: "create_issue", Project: "AEGO", Title: "From chat", Severity: "", Priority: "high", Estimate: estimate}, {Kind: "create_issue", Project: "NOPE", Title: "Bad"},
		{Kind: "create_tree", Project: "AEGO", Tree: []service.TreeNode{{Ref: "e", Type: "epic", Title: "E"}}}}}, 1, 1))
	title := "Idea"
	must(svc.CreateIdea(ctx, s.owner, service.IdeaInput{Title: &title, Body: &title, Tags: &[]string{"x"}, RemindOn: domain.Some("2030-01-01"), Project: domain.Some("AEGO")}))(t)
	must(svc.CreateToken(ctx, s.owner, service.TokenInput{Name: "bot", Kind: "mcp", Scopes: []string{"issues:read"}, Projects: []string{"AEGO"}, Days: 3}))(t)
	must(svc.Invite(ctx, s.owner, "AEGO", service.Invite{Role: "member", Provider: "github", Subject: "77"}))(t)
	must(svc.Invite(ctx, s.owner, "TERN", service.Invite{Role: "member", Login: "outsider"}))(t)
	ok(t, svc.Ban(ctx, s.owner, "TERN", "outsider", "spam", true))
	ok(t, svc.Ban(ctx, s.owner, "TERN", "outsider", "", false))
	must(svc.ConnectRepository(ctx, s.owner, "AEGO", service.RepositoryInput{URL: "https://git.test/me/aego"}))(t)
	must(svc.ConnectRepository(ctx, s.owner, "AEGO", service.RepositoryInput{URL: "https://github.com/me/aego"}))(t)
	must(svc.AddOAuthClient(ctx, service.System(), "Agent", []string{"http://127.0.0.1/cb"}))(t)
	s.agent(bug, sent)
	for range 3 {
		must(svc.Deliver(ctx))(t)
		_, err := svc.Pool().Exec(ctx, `update outbox set seq = id where seq is null`)
		ok(t, err)
	}
	must(svc.Deliver(ctx))(t)
}

// agent leaves entries in every state and runs of every kind.
func (s *site) agent(bug service.IssueRef, chat service.ChatSent) {
	t, svc, ctx := s.t, s.app.Service, context.Background()
	old := must(svc.Remember(ctx, s.owner, "AEGO", service.Remember{Title: "Closed plan NIGHTFALL", Pinned: true}))(t)
	must(svc.Remember(ctx, s.owner, "AEGO", service.Remember{Title: "Main bug is fixed in the editor", Kind: "constraint", Body: "Body", Reason: "Why", Issue: bug.Key, Open: true, Replaces: &old.ID}))(t)
	must(svc.Remember(ctx, s.owner, "AEGO", service.Remember{Title: "Main code lives in Go", Kind: "fact"}))(t)
	_, err := svc.Pool().Exec(ctx, `insert into memories (project_id, kind, state, title, quote) select id, 'convention', 'proposed', 'Main names are short', 'names are short' from projects where key = 'AEGO'`)
	ok(t, err)
	_, err = svc.Pool().Exec(ctx, `insert into memory_uses (memory_id, issue_id) select id, $1 from memories where state <> 'proposed'`, bug.ID)
	ok(t, err)
	for kind, state := range map[string]string{"analysis": "", "plan": "Codex did not answer in time", "memory": "", "chat": ""} {
		arg := db.AddRunParams{Kind: kind, ProjectID: &bug.ProjectID, UserID: s.owner.ID(), IssueID: &bug.ID, Title: "Run", Model: "gpt"}
		if kind == "chat" {
			arg.ProjectID, arg.IssueID, arg.Subject = nil, nil, &chat.Reply
		}
		r := must(svc.BeginRun(ctx, arg, chat.Thread))(t)
		for _, tool := range []string{"think", "recall", "find_issues", "read_issue", "list_files", "search_code", "read_file", "commits", "read_commit"} {
			ok(t, must(r.Step(ctx, tool, "NIGHTFALL target", tool == "read_file"))(t).End(ctx, "Looks", 2, tool != "commits"))
		}
		if kind != "memory" {
			ok(t, r.End(ctx, state))
		}
	}
}

func (s *site) one(query string) string {
	s.t.Helper()
	var v string
	ok(s.t, s.app.Service.Pool().QueryRow(context.Background(), query).Scan(&v))
	return v
}

var (
	badMarks = regexp.MustCompile(`ZgotmplZ|%!|&lt;no value&gt;|<no value>`)
	links    = regexp.MustCompile(`href="(/[^"#]*)`)
)

func TestEveryPage(t *testing.T) {
	s := start(t)
	s.fill()
	pages := []string{"/", "/all", "/assigned", "/issues", "/inbox", "/inbox/AEGO-2", "/inbox?slice=ready", "/inbox/notifications", "/inbox/held", "/ideas", "/favorites", "/search?q=bug", "/search?q=AEGO-1", "/new", "/new?project=AEGO&type=epic", "/menu", "/projects", "/projects?scope=archived", "/projects/new",
		"/p/AEGO", "/p/AEGO/board", "/p/AEGO/board?assignee=me", "/p/AEGO/issues?priority=urgent&state=all", "/p/AEGO/roadmap", "/p/AEGO/releases", "/p/AEGO/members", "/p/AEGO/settings", "/p/AEGO/settings/codex", "/p/AEGO/settings/columns", "/p/AEGO/settings/labels", "/p/AEGO/settings/repositories", "/p/AEGO/settings/mail", "/p/AEGO/report", "/p/AEGO/sent", "/p/AEGO/sent?key=AEGO-2",
		"/p/TERN", "/i/AEGO-1", "/i/AEGO-1/history", "/p/AEGO/memory", "/p/AEGO/memory?q=main", "/p/AEGO/memory?q=nothing", "/p/AEGO/memory?view=time", "/p/AEGO/memory?state=proposed", "/codex/activity", "/codex/activity?project=AEGO", "/i/AEGO-1/brief.md", "/i/AEGO-2", "/i/AEGO-3", "/i/AEGO-4", "/settings", "/settings/notifications", "/settings/security", "/settings/tokens", "/settings/tokens/new", "/codex", "/codex/setup", "/admin", "/invite", "/mail/confirm", "/mail/off/x", "/docs/api", "/login?fresh=1",
		"/p/AEGO/releases/" + s.one("select id::text from releases"), "/ideas/" + s.one("select id::text from ideas"), "/ideas/" + s.one("select id::text from ideas") + "/convert?kind=project", "/codex/" + s.one("select id::text from chat_threads"), "/settings/tokens/" + s.one("select id::text from api_tokens"),
		"/oauth/authorize?response_type=code&code_challenge_method=S256&redirect_uri=http%3A%2F%2F127.0.0.1%3A5000%2Fcb&code_challenge=" + strings.Repeat("a", 43) + "&client_id=" + s.one("select id from oauth_clients")}
	seen := map[string]bool{}
	for _, lang := range []string{"en", "ru"} {
		for _, path := range pages {
			got := s.get(path, s.secret, "Accept-Language", lang)
			if got.status != http.StatusOK || badMarks.MatchString(got.body) {
				t.Errorf("%s %s: %d %s", lang, path, got.status, badMarks.FindString(got.body))
			}
			if !strings.HasSuffix(path, ".md") && strings.Contains(got.body, "<script>alert") || strings.Contains(got.body, "<b>two</b>") {
				t.Errorf("%s shows raw markup", path)
			}
			for _, m := range links.FindAllStringSubmatch(got.body, -1) {
				seen[html.UnescapeString(m[1])] = true
			}
		}
	}
	for link := range seen {
		if strings.HasPrefix(link, "/auth/") {
			continue
		}
		if got := s.get(link, s.secret); got.status >= 400 {
			t.Errorf("a page links to %s, it answers %d", link, got.status)
		}
	}
	for path, parts := range map[string]string{"/": "sub,board,tabs,side", "/i/AEGO-1": "head,text,body,props,log,dialogs", "/i/AEGO-3": "head,text,tree,criteria,props,log,dialogs", "/inbox": "queue,tabs,detail", "/p/AEGO/board": "board,tabs", "/new": "modal", "/i/AEGO-2": "panel", "/search?q=x": "found", "/p/AEGO": "numbers,activity", "/codex/setup": "state", "/p/AEGO/memory": "list", "/codex/activity": "runs", "/i/AEGO-4": "agent", "/inbox/held": "list,tabs", "/p/AEGO/roadmap": "list"} {
		if got := s.get(path, s.secret, "X-Part", parts); got.status != http.StatusOK {
			t.Errorf("%s with %s: %d", path, parts, got.status)
		}
	}
}

func TestGuestsSeeOnlyPublicThings(t *testing.T) {
	s := start(t)
	s.fill()
	for _, session := range []string{"", s.outside} {
		for _, path := range []string{"/p/TERN", "/p/TERN/board", "/i/TERN-1", "/p/TERN/settings", "/codex/setup", "/admin", "/i/TERN-1/history", "/i/TERN-1/brief.md", "/p/TERN/memory", "/p/AEGO/memory"} {
			if got := s.get(path, session); got.status == http.StatusOK || strings.Contains(got.body, "Secret plans") || strings.Contains(got.body, "Hidden work") {
				t.Errorf("%s is open: %d", path, got.status)
			}
		}
		for _, path := range []string{"/i/AEGO-1", "/i/AEGO-1/brief.md", "/p/AEGO", "/codex/activity", "/search?q=closed+plan"} {
			if got := s.get(path, session); strings.Contains(got.body, "NIGHTFALL") {
				t.Errorf("%s shows the memory or the work of the agent", path)
			}
		}
		for _, path := range []string{"/search?q=Hidden", "/", "/issues"} {
			if got := s.get(path, session); strings.Contains(got.body, "Hidden work") || strings.Contains(got.body, "Secret plans") {
				t.Errorf("%s leaks a closed project", path)
			}
		}
	}
	public := s.get("/i/AEGO-1", "")
	if public.status != 200 || strings.Contains(strings.Split(public.body, "</head>")[0], "Main bug") || !strings.Contains(public.body, `property="og:title" content="AEGO-1 · `) || !strings.Contains(public.body, "/og/i/AEGO-1.png") {
		t.Fatal("a public issue needs a link preview")
	}
	if strings.Contains(public.body, "data-do") {
		t.Error("a guest gets no forms")
	}
	for _, session := range []string{"", s.outside} {
		if strings.Contains(s.get("/i/AEGO-2", session).body, "Look here") {
			t.Error("notes about code are only for the team")
		}
	}
	neutral, closed, open := s.get("/og/goish.png", ""), s.get("/og/i/TERN-1.png", s.secret), s.get("/og/i/AEGO-1.png", "")
	if neutral.body != closed.body || open.body == neutral.body || open.header.Get("Content-Type") != "image/png" {
		t.Fatal("previews of closed issues must look like the neutral one")
	}
	if got := s.get("/issues", ""); got.status != http.StatusSeeOther || !strings.HasPrefix(got.header.Get("Location"), "/login?next=") {
		t.Fatalf("%d %s", got.status, got.header.Get("Location"))
	}
}

func TestFormsNeedTheirToken(t *testing.T) {
	s := start(t)
	s.fill()
	v := url.Values{"title": {"By form"}, "labels:l": {""}, "_next": {"/i/{key}"}}
	for name, got := range map[string]page{"no token": s.form("/do/post/projects/AEGO/issues", s.secret, v), "token of another person": s.form("/do/post/projects/AEGO/issues", s.secret, url.Values{"title": {"x"}, "_csrf": {s.outCSRF}}),
		"other site": s.form("/do/post/projects/AEGO/issues", s.secret, url.Values{"title": {"x"}, "_csrf": {s.csrf}}, "Origin", "https://evil.test"), "cross-site fetch": s.form("/do/post/projects/AEGO/issues", s.secret, url.Values{"title": {"x"}, "_csrf": {s.csrf}}, "Sec-Fetch-Site", "cross-site"),
		"sign out": s.form("/auth/logout", s.secret, url.Values{}), "oauth": s.form("/admin/clients", s.secret, url.Values{"name": {"x"}, "redirects": {"https://evil.test"}})} {
		if got.status != http.StatusForbidden {
			t.Errorf("%s: %d", name, got.status)
		}
	}
	v.Set("_csrf", s.csrf)
	got := s.form("/do/post/projects/AEGO/issues", s.secret, v)
	if got.status != http.StatusSeeOther || !strings.HasPrefix(got.header.Get("Location"), "/i/AEGO-") {
		t.Fatalf("%d %s %s", got.status, got.header.Get("Location"), got.body)
	}
	v.Set("_next", "https://evil.test/{key}")
	if to := s.form("/do/post/projects/AEGO/issues", s.secret, v).header.Get("Location"); to != "/" {
		t.Fatalf("redirect leaves the tracker: %s", to)
	}
	for _, next := range []string{"//evil.test", "https://evil.test", `/\evil.test`, "javascript:alert(1)"} {
		if got := s.get("/login?next="+url.QueryEscape(next), s.secret); got.header.Get("Location") != "/" {
			t.Errorf("%s redirects to %s", next, got.header.Get("Location"))
		}
	}
	got = s.form("/do/post/projects/TERN/issues", s.outside, url.Values{"title": {"x"}, "_csrf": {s.outCSRF}}, "Accept", "application/json", "Accept-Language", "ru")
	if got.status != http.StatusNotFound || !strings.Contains(got.body, "Не найдено") {
		t.Fatalf("%d %s", got.status, got.body)
	}
}

func TestFormFieldsAndFiles(t *testing.T) {
	s := start(t)
	s.fill()
	var b strings.Builder
	m := multipart.NewWriter(&b)
	for k, v := range map[string]string{"_csrf": s.csrf, "title": "With a file", "checklist:lines": "one\r\n\r\ntwo", "due_on:o": "", "severity:o": "", "priority": "high"} {
		ok(t, m.WriteField(k, v))
	}
	f := must(m.CreateFormFile("file", "log.txt"))(t)
	must(f.Write([]byte("hello")))(t)
	ok(t, m.Close())
	got := s.send(http.MethodPost, "/do/post/projects/AEGO/issues", s.secret, strings.NewReader(b.String()), "Content-Type", m.FormDataContentType(), "Accept", "application/json")
	var made struct{ Key string }
	ok(t, json.Unmarshal([]byte(got.body), &made))
	d := must(s.app.Service.Issue(t.Context(), s.owner, made.Key))(t)
	if len(d.Files) != 1 || len(d.Checklist) != 2 || d.Priority != "high" || d.DueOn != nil {
		t.Fatalf("%+v", d)
	}
	file := s.get("/files/"+d.Files[0].ID.String(), s.secret)
	if file.body != "hello" || !strings.HasPrefix(file.header.Get("Content-Disposition"), "attachment") || file.header.Get("Content-Security-Policy") == "" {
		t.Fatalf("%d %v", file.status, file.header)
	}
}

func TestAnswerHeaders(t *testing.T) {
	s := start(t)
	got := s.get("/", s.secret)
	policy := got.header.Get("Content-Security-Policy")
	for _, part := range []string{"default-src 'none'", "script-src 'self' 'nonce-", "frame-ancestors 'none'", "base-uri 'none'"} {
		if !strings.Contains(policy, part) {
			t.Errorf("no %s in %s", part, policy)
		}
	}
	for name, value := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "same-origin", "Cache-Control": "private, no-store"} {
		if got.header.Get(name) != value {
			t.Errorf("%s: %q", name, got.header.Get(name))
		}
	}
	css := regexp.MustCompile(`/assets/css/app\.[0-9a-f]{10}\.css`).FindString(got.body)
	asset := s.get(css, "")
	if asset.status != 200 || !strings.Contains(asset.header.Get("Cache-Control"), "immutable") || !regexp.MustCompile(`/assets/fonts/golos-latin\.[0-9a-f]{10}\.woff2`).MatchString(asset.body) {
		t.Fatalf("%q %d", css, asset.status)
	}
	if got := s.get("/assets/css/app.css", ""); got.status != http.StatusNotFound {
		t.Fatal("only hashed names are served")
	}
	if got := s.get("/readyz", ""); got.status != http.StatusOK {
		t.Fatal(got.body)
	}
	s.app.leaving.Store(true)
	if got := s.get("/readyz", ""); got.status != http.StatusServiceUnavailable {
		t.Fatal("a stopping server must not look ready")
	}
}

func TestWebhooksOfBothHosts(t *testing.T) {
	s := start(t)
	s.fill()
	body := `{"ref":"refs/heads/main","repository":{"id":5,"full_name":"me/aego","private":false,"default_branch":"main"},"sender":{"login":"me"},"commits":[{"id":"` + strings.Repeat("b", 40) + `","message":"AEGO-1 Fix","timestamp":"2026-12-31T10:00:00Z","author":{"name":"me","username":"me"}}]}`
	sent := 0
	for _, r := range must(s.app.Service.Repositories(t.Context(), s.owner, "AEGO"))(t) {
		r = must(s.app.Service.RotateHook(t.Context(), s.owner, r.ID))(t)
		path := strings.TrimPrefix(r.HookURL, s.url)
		sign := func(secret string) string {
			h := hmac.New(sha256.New, []byte(secret))
			h.Write([]byte(body))
			return hex.EncodeToString(h.Sum(nil))
		}
		headers := func(sum string) []string {
			if r.Provider == "github" {
				return []string{"X-GitHub-Event", "push", "X-GitHub-Delivery", "d-1", "X-Hub-Signature-256", "sha256=" + sum}
			}
			return []string{"X-Gitea-Event", "push", "X-Gitea-Delivery", "d-1", "X-Gitea-Signature", sum}
		}
		if got := s.send(http.MethodPost, path, "", strings.NewReader(body), headers(sign("wrong"))...); got.status != http.StatusUnauthorized {
			t.Fatalf("%s accepts a wrong signature: %d", r.Provider, got.status)
		}
		for range 2 {
			if got := s.send(http.MethodPost, path, "", strings.NewReader(body), headers(sign(r.HookSecret))...); got.status != http.StatusAccepted {
				t.Fatalf("%s: %d %s", r.Provider, got.status, got.body)
			}
		}
		sent++
	}
	if d := must(s.app.Service.Issue(t.Context(), s.owner, "AEGO-1"))(t); sent != 2 || len(d.Commits) != 1 || len(d.Commits[0].Hosts) != 2 {
		t.Fatalf("one commit on two hosts must be shown once: %+v", d.Commits)
	}
}

func TestSignInKeepsItsState(t *testing.T) {
	s := start(t)
	begin := s.get("/auth/github/start?next=/ideas", "")
	to := must(url.Parse(begin.header.Get("Location")))(t)
	if to.Host != "github.com" || to.Query().Get("code_challenge_method") != "S256" || to.Query().Get("state") == "" {
		t.Fatal(to)
	}
	cookie := strings.SplitN(begin.header.Get("Set-Cookie"), ";", 2)[0]
	for _, path := range []string{"/auth/github/callback?code=x&state=wrong", "/auth/gitea/callback?code=x&state=" + to.Query().Get("state")} {
		if got := s.get(path, "", "Cookie", cookie); got.status != http.StatusBadRequest {
			t.Errorf("%s: %d", path, got.status)
		}
	}
	if got := s.get("/auth/github/callback?code=x&state="+to.Query().Get("state"), ""); got.status != http.StatusBadRequest {
		t.Fatal("a sign-in without its cookie must fail")
	}
}

func TestDictionaryReachesTheBrowser(t *testing.T) {
	s := start(t)
	body := s.get("/", s.secret).body
	ru := regexp.MustCompile(`/assets/js/ru\.[0-9a-f]{10}\.js`).FindString(body)
	if got := s.get(ru, ""); !strings.Contains(got.body, i18n.T("ru", "Undo")) {
		t.Fatal(ru, got.status)
	}
}
