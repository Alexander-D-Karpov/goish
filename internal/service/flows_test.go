package service_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/githost"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func deliver(t *testing.T, s *service.Service) {
	t.Helper()
	for {
		n, err := s.Deliver(t.Context())
		ok(t, err)
		if n == 0 {
			return
		}
	}
}

func notices(t *testing.T, s *service.Service, a *service.Actor) []string {
	t.Helper()
	rows, _, err := s.Notifications(t.Context(), a, 0)
	ok(t, err)
	out := []string{}
	for _, n := range rows {
		out = append(out, n.Kind)
	}
	return out
}

func TestT13T14Triage(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "author")
	testkit.Project(t, s, a, "AEGO", true)
	r := must(s.SubmitReport(t.Context(), b, "AEGO", service.SubmitReport{Text: "Sprites disappear"}))(t)
	if r.Intake != "pending" || r.Key != "AEGO-1" {
		t.Fatalf("%+v", r)
	}
	deliver(t, s)
	if n := notices(t, s, a); len(n) != 1 || n[0] != "report" {
		t.Fatal(n)
	}
	must(s.TriageIssue(t.Context(), a, r.Key, service.TriageInput{Action: "ask", Version: r.Version, Note: "Which version?"}))(t)
	must(s.AddComment(t.Context(), b, r.Key, service.AddComment{Body: "0.16"}))(t)
	d := must(s.Issue(t.Context(), a, r.Key))(t)
	if d.NeedsReply || d.Intake != "pending" {
		t.Fatalf("%+v", d.Card)
	}
	var won atomic.Int32
	var wg sync.WaitGroup
	for _, in := range []service.TriageInput{{Action: "accept", Version: d.Version, Severity: "major"}, {Action: "decline", Version: d.Version, Note: "no"}} {
		wg.Go(func() {
			if _, err := s.TriageIssue(t.Context(), a, r.Key, in); err == nil {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d decisions", won.Load())
	}
	deliver(t, s)
	decisions := 0
	for _, n := range notices(t, s, b) {
		if n == "decision" {
			decisions++
		}
	}
	if decisions != 1 {
		t.Fatalf("%d decision notices", decisions)
	}
	first := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{})
	dup := must(s.SubmitReport(t.Context(), b, "AEGO", service.SubmitReport{Text: "Same thing again"}))(t)
	x := must(s.TriageIssue(t.Context(), a, dup.Key, service.TriageInput{Action: "duplicate", Version: dup.Version, Target: first.Key}))(t)
	must(s.TriageIssue(t.Context(), a, dup.Key, service.TriageInput{Action: "return", Version: x.Version}))(t)
	d = must(s.Issue(t.Context(), a, dup.Key))(t)
	if d.Intake != "pending" || d.ClosedAt != nil || d.Resolution != nil || d.DuplicateOf != "" {
		t.Fatalf("%+v", d.Card)
	}
}

func TestT15Hide(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "author")
	testkit.Project(t, s, a, "AEGO", true)
	r := must(s.SubmitReport(t.Context(), b, "AEGO", service.SubmitReport{Text: "unmistakable spam"}))(t)
	h := must(s.TriageIssue(t.Context(), a, r.Key, service.TriageInput{Action: "hide", Version: r.Version, Note: "spam"}))(t)
	_, err := s.Issue(t.Context(), b, r.Key)
	want(t, err, "not_found")
	if !must(s.Search(t.Context(), b, "unmistakable", "", false))(t).Empty() {
		t.Fatal("hidden text is searchable")
	}
	must(s.TriageIssue(t.Context(), a, r.Key, service.TriageInput{Action: "restore", Version: h.Version}))(t)
	must(s.Issue(t.Context(), b, r.Key))(t)
}

func TestT55Quarantine(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "author")
	testkit.Project(t, s, a, "AEGO", true)
	policy := must(s.Policy(t.Context(), a, "AEGO"))(t).Policy
	policy.Mode = "auto"
	must(s.SetPolicy(t.Context(), a, "AEGO", policy))(t)
	must(s.ChangeCodex(t.Context(), a, "", func(c *service.CodexSettings) { c.Connected = true }))(t)
	k := testkit.With(b, uuid.New())
	one := must(s.SubmitReport(t.Context(), k, "AEGO", service.SubmitReport{Text: "normal"}))(t)
	if again := must(s.SubmitReport(t.Context(), k, "AEGO", service.SubmitReport{Text: "normal"}))(t); again.Key != one.Key || one.AnalysisState != "needs_approval" {
		t.Fatalf("%+v %+v", one, again)
	}
	jobs := func() (n int) {
		ok(t, s.Pool().QueryRow(t.Context(), `select count(*) from jobs where kind = 'analysis'`).Scan(&n))
		return n
	}
	before := jobs()
	held := must(s.SubmitReport(t.Context(), b, "AEGO", service.SubmitReport{Text: "https://a.test https://b.test https://c.test https://d.test https://e.test"}))(t)
	if held.Intake != "held" || held.Key != "" || jobs() != before {
		t.Fatalf("%+v", held)
	}
	x := must(s.DecideHeld(t.Context(), a, *held.Held, true, false))(t)
	y := must(s.DecideHeld(t.Context(), a, *held.Held, true, false))(t)
	if x.Key != y.Key || x.Key == "" || jobs() != before {
		t.Fatalf("%+v %+v %d", x, y, jobs())
	}
	var err error
	for n := range 6 {
		if _, err = s.SubmitReport(t.Context(), b, "AEGO", service.SubmitReport{Text: fmt.Sprint("report ", n)}); err != nil {
			break
		}
	}
	want(t, err, "rate_limited")
}

func TestT23T24Ideas(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "dev")
	testkit.Project(t, s, a, "AEGO", true)
	testkit.Member(t, s, a, "AEGO", "dev", "maintainer")
	i := must(s.CreateIdea(t.Context(), a, service.IdeaInput{Title: ptr("Compact index"), Body: ptr("private notes"), Project: domain.Some("AEGO")}))(t)
	_, err := s.Idea(t.Context(), b, i.ID)
	want(t, err, "not_found")
	if l := must(s.Ideas(t.Context(), b, service.IdeaFilter{}))(t); len(l) != 0 {
		t.Fatal("ideas are personal")
	}
	in := service.ConvertIdea{Version: i.Version, Kind: "issue", Project: "AEGO"}
	_, err = s.ConvertIdea(t.Context(), a, i.ID, in)
	want(t, err, "confirm_required")
	in.Public = true
	one := must(s.ConvertIdea(t.Context(), a, i.ID, in))(t)
	two := must(s.ConvertIdea(t.Context(), a, i.ID, in))(t)
	if one.Key != two.Key {
		t.Fatal("one conversion per idea")
	}
	d := must(s.Issue(t.Context(), b, one.Key))(t)
	if d.Title != "Compact index" || strings.Contains(d.Body, "private") {
		t.Fatalf("%+v", d)
	}
	other := must(s.CreateIdea(t.Context(), a, service.IdeaInput{Title: ptr("Debugger")}))(t)
	_, err = s.ConvertIdea(t.Context(), a, other.ID, service.ConvertIdea{Version: other.Version, Kind: "project", Create: &service.CreateProject{Key: "AEGO"}})
	want(t, err, "invalid")
	if v := must(s.Idea(t.Context(), a, other.ID))(t); v.State != "new" || v.Version != other.Version {
		t.Fatalf("%+v", v)
	}
	made := must(s.ConvertIdea(t.Context(), a, other.ID, service.ConvertIdea{Version: other.Version, Kind: "project", Create: &service.CreateProject{Key: "DBG", TimeZone: "UTC"}}))(t)
	if p := must(s.ProjectView(t.Context(), a, made.Key))(t); p.Visibility != "private" {
		t.Fatal(p)
	}
}

func TestT25Reminders(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	now := time.Date(2027, 1, 10, 5, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return now })
	must(s.UpdateProfile(t.Context(), a, service.ProfileInput{TimeZone: ptr("Europe/Moscow")}))(t)
	i := must(s.CreateIdea(t.Context(), a, service.IdeaInput{Title: ptr("Later"), RemindOn: domain.Some("2027-01-10")}))(t)
	i = must(s.UpdateIdea(t.Context(), a, i.ID, service.IdeaInput{Version: i.Version, RemindOn: domain.Some("2027-01-12")}))(t)
	count := func() int { ok(t, s.Remind(t.Context())); deliver(t, s); return len(notices(t, s, a)) }
	now = time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	if count() != 0 {
		t.Fatal("a cancelled date must stay silent")
	}
	now = time.Date(2027, 1, 12, 5, 59, 0, 0, time.UTC)
	if count() != 0 {
		t.Fatal("too early for 09:00 in Moscow")
	}
	now = time.Date(2027, 1, 12, 6, 1, 0, 0, time.UTC)
	if first, again := count(), count(); first != 1 || again != 1 {
		t.Fatal("exactly one reminder expected")
	}
	must(s.DeleteIdea(t.Context(), a, i.ID, true))(t)
	if v := must(s.DeleteIdea(t.Context(), a, i.ID, false))(t); v.Deleted || v.Title != "Later" {
		t.Fatal(v)
	}
}

func TestT26T57Search(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "reader")
	testkit.Project(t, s, a, "AEGO", true)
	testkit.Project(t, s, a, "TERN", false)
	i := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "Пропадают спрайты в редакторе", Body: "renderer.FlushBatch теряет кадр"})
	testkit.Issue(t, s, a, "TERN", service.CreateIssue{Title: "xyzzyprivate"})
	must(s.AddComment(t.Context(), a, i.Key, service.AddComment{Body: "commentword here"}))(t)
	must(s.AddChecklist(t.Context(), a, i.Key, []string{"checkword item"}))(t)
	must(s.CreateIdea(t.Context(), a, service.IdeaInput{Title: ptr("ideaword")}))(t)
	for _, q := range []string{"спрайтов", "FlushBatch", "aego-1", "редактор"} {
		r := must(s.Search(t.Context(), b, q, "", false))(t)
		if len(r.Issues)+len(r.Exact) == 0 {
			t.Errorf("%s is not found", q)
		}
	}
	if r := must(s.Search(t.Context(), b, "commentword", "", false))(t); len(r.Comments) != 1 || r.Comments[0].Issue != i.Key {
		t.Fatalf("%+v", r)
	}
	if r := must(s.Search(t.Context(), b, "checkword", "", false))(t); len(r.Checks) != 1 {
		t.Fatalf("%+v", r)
	}
	for _, q := range []string{"xyzzyprivate", "ideaword", "TERN-1"} {
		if !must(s.Search(t.Context(), b, q, "", false))(t).Empty() {
			t.Errorf("%s leaked", q)
		}
		if must(s.Search(t.Context(), a, q, "", false))(t).Empty() {
			t.Errorf("%s is hidden from its owner", q)
		}
	}
	must(s.Search(t.Context(), a, `we"ird & (q'uery | ! <b>`, "", true))(t)
}

func TestT27Notifications(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "dev")
	testkit.Project(t, s, a, "AEGO", false)
	testkit.Member(t, s, a, "AEGO", "dev", "member")
	i := testkit.Issue(t, s, b, "AEGO", service.CreateIssue{})
	must(s.AddComment(t.Context(), a, i.Key, service.AddComment{Body: "look @dev"}))(t)
	deliver(t, s)
	_, err := s.Pool().Exec(t.Context(), `update outbox set delivered_at = null`)
	ok(t, err)
	deliver(t, s)
	rows, unread, err := s.Notifications(t.Context(), b, 0)
	ok(t, err)
	if len(rows) != 1 || rows[0].Kind != "mention" || unread != 1 {
		t.Fatalf("%+v", rows)
	}
	must(s.AddComment(t.Context(), a, i.Key, service.AddComment{Body: "newer"}))(t)
	deliver(t, s)
	ok(t, s.ReadNotifications(t.Context(), b, rows[0].ID, 0))
	if _, unread, _ = s.Notifications(t.Context(), b, 0); unread != 1 {
		t.Fatalf("%d unread", unread)
	}
	ok(t, s.RemoveMember(t.Context(), a, "AEGO", b.User.ID))
	if rows, unread, _ = s.Notifications(t.Context(), b, 0); len(rows) != 0 || unread != 0 {
		t.Fatal("notices of a closed project must disappear")
	}
}

func TestT29Replay(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "dev")
	testkit.Project(t, s, a, "AEGO", false)
	testkit.Member(t, s, a, "AEGO", "dev", "member")
	k := testkit.With(b, uuid.New())
	must(s.CreateIssue(t.Context(), k, "AEGO", service.CreateIssue{Title: "x"}))(t)
	ok(t, s.RemoveMember(t.Context(), a, "AEGO", b.User.ID))
	_, err := s.CreateIssue(t.Context(), k, "AEGO", service.CreateIssue{Title: "x"})
	want(t, err, "not_found")
}

func TestT34Confirmations(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	p := testkit.Project(t, s, a, "AEGO", false)
	i := must(s.CreateIdea(t.Context(), a, service.IdeaInput{Title: ptr("Private thought")}))(t)
	agent := testkit.Token(a, "mcp", service.Grant{Projects: []uuidT{p.ID}, Scopes: []string{service.ScopeIdeasRead, service.ScopeIdeasConvert, service.ScopeIssuesWrite, service.ScopeProjectsCreate}})
	c := must(s.ProposeConversion(t.Context(), agent, i.ID, service.ConvertIdea{Kind: "issue", Project: "AEGO"}))(t)
	_, err := s.Execute(t.Context(), agent, c.ID, "convert_idea")
	want(t, err, "confirm_required")
	want(t, s.Confirm(t.Context(), agent, c.ID), "forbidden")
	ok(t, s.Confirm(t.Context(), a, c.ID))
	other := testkit.Token(a, "mcp", *agent.Grant)
	_, err = s.Execute(t.Context(), other, c.ID, "convert_idea")
	want(t, err, "not_found")
	x := must(s.Execute(t.Context(), agent, c.ID, "convert_idea"))(t)
	y := must(s.Execute(t.Context(), agent, c.ID, "convert_idea"))(t)
	var one, two service.Conversion
	ok(t, json.Unmarshal(x, &one))
	ok(t, json.Unmarshal(y, &two))
	if one.Key != "AEGO-1" || one != two {
		t.Fatalf("%s %s", x, y)
	}
	np := must(s.ProposeProject(t.Context(), agent, service.CreateProject{Key: "NEW", Name: "New"}))(t)
	_, err = s.Execute(t.Context(), agent, np.ID, "create_project")
	want(t, err, "confirm_required")
	_, err = s.Project(t.Context(), a, "NEW")
	want(t, err, "not_found")
}

func TestT42T43Hierarchy(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	tree := []service.TreeNode{{Ref: "e", Type: "epic", Title: "Epic"}, {Ref: "s", Parent: "e", Type: "story", Title: "Story", Criteria: []string{"works"}}}
	for n := range 8 {
		tree = append(tree, service.TreeNode{Ref: fmt.Sprint("t", n), Parent: "s", Type: "task", Title: fmt.Sprint("Task ", n), Estimate: &domain.Estimate{Min: 10, Likely: 20, Max: 30}})
	}
	tree[3].BlockedBy = []string{"t0"}
	i := must(s.CreateIdea(t.Context(), a, service.IdeaInput{Title: ptr("Big")}))(t)
	broken := append(append([]service.TreeNode{}, tree...), service.TreeNode{Ref: "bad", Parent: "t1", Type: "epic", Title: "wrong"})
	_, err := s.ConvertIdea(t.Context(), a, i.ID, service.ConvertIdea{Version: i.Version, Kind: "tree", Project: "AEGO", Tree: broken})
	want(t, err, "invalid")
	if n := len(must(s.Issues(t.Context(), a, service.Filter{Projects: []string{"AEGO"}}))(t).Items); n != 0 {
		t.Fatalf("%d issues left by a failed plan", n)
	}
	c := must(s.ConvertIdea(t.Context(), a, i.ID, service.ConvertIdea{Version: i.Version, Kind: "tree", Project: "AEGO", Tree: tree}))(t)
	tr := must(s.Tree(t.Context(), a, c.Key))(t)
	if tr.Progress.Total != 8 || tr.Progress.Estimate.Likely != 160 || tr.Items[0].Type != "epic" {
		t.Fatalf("%+v", tr.Progress)
	}
	task := must(s.Issue(t.Context(), a, "AEGO-3"))(t)
	must(s.Move(t.Context(), a, task.Key(), service.Move{Version: task.Version, Group: "done"}))(t)
	if tr = must(s.Tree(t.Context(), a, c.Key))(t); tr.Progress.Done != 1 || tr.Progress.Percent != 12 || tr.Progress.Remaining.Likely != 140 {
		t.Fatalf("%+v", tr.Progress)
	}
	story := must(s.Issue(t.Context(), a, "AEGO-2"))(t)
	_, err = s.Move(t.Context(), a, story.Key(), service.Move{Version: story.Version, Group: "done"})
	want(t, err, "unfinished")
	_, err = s.SetParent(t.Context(), a, c.Key, service.SetParent{Version: tr.Items[0].Version, Parent: ptr("AEGO-2")})
	want(t, err, "invalid")
	if kids := must(s.Children(t.Context(), a, "AEGO-2"))(t); len(kids) != 8 {
		t.Fatalf("%d children", len(kids))
	}
}

func TestT45Release(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	r := must(s.CreateRelease(t.Context(), a, "AEGO", service.ReleaseInput{Name: ptr("0.17")}))(t)
	next := must(s.CreateRelease(t.Context(), a, "AEGO", service.ReleaseInput{Name: ptr("0.18")}))(t)
	done := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "Fixed crash", Type: "bug", ReleaseID: &r.ID})
	open := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "Later", ReleaseID: &r.ID})
	m := must(s.Move(t.Context(), a, done.Key, service.Move{Version: done.Version, Group: "done"}))(t)
	v, _, err := s.Release(t.Context(), a, r.ID)
	ok(t, err)
	if v.Total != 2 || v.Done != 1 || !strings.Contains(v.Draft, "Fixed crash") {
		t.Fatalf("%+v", v)
	}
	_, err = s.PublishRelease(t.Context(), a, r.ID, service.PublishRelease{Version: r.Version, Notes: v.Draft})
	want(t, err, "confirm_required")
	pub := must(s.PublishRelease(t.Context(), a, r.ID, service.PublishRelease{Version: r.Version, Notes: v.Draft, MoveTo: &next.ID}))(t)
	if d := must(s.Issue(t.Context(), a, open.Key))(t); *d.ReleaseID != next.ID {
		t.Fatal("unfinished work must move")
	}
	must(s.Move(t.Context(), a, done.Key, service.Move{Version: m.Version, Group: "todo"}))(t)
	v, _, err = s.Release(t.Context(), a, r.ID)
	ok(t, err)
	if v.Notes != pub.Notes || len(v.Items) != 1 {
		t.Fatalf("%+v", v)
	}
	must(s.Roadmap(t.Context(), a, "AEGO"))(t)
}

func TestT71T72Git(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "reader")
	testkit.Project(t, s, a, "AEGO", true)
	testkit.Project(t, s, a, "TERN", true)
	i := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Group: "in_progress"})
	j := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{})
	testkit.Issue(t, s, a, "TERN", service.CreateIssue{})
	for _, bad := range []string{"http://git.test/a/b", "https://user:pw@git.test/a/b", "https://evil.test/a/b", "https://git.test/a", "https://git.test/a/../b", "https://git.test/a/b?x=1"} {
		_, err := s.ConnectRepository(t.Context(), a, "AEGO", service.RepositoryInput{URL: bad})
		want(t, err, "invalid")
	}
	gitea := must(s.ConnectRepository(t.Context(), a, "AEGO", service.RepositoryInput{URL: "https://git.test/sanspie/aego"}))(t)
	github := must(s.ConnectRepository(t.Context(), a, "AEGO", service.RepositoryInput{URL: "https://github.com/sanspie/aego.git"}))(t)
	sha := strings.Repeat("ab12", 10)
	push := func(provider, delivery string, remote int64, private bool) githost.Event {
		return githost.Event{Provider: provider, Delivery: delivery, Kind: "push", Remote: remote, Private: private, Branch: "main", Commits: []githost.Commit{{SHA: sha, Message: "Fix batch AEGO-1, AEGO-2 and TERN-1", Author: "me", Time: time.Now()}}}
	}
	ok(t, s.GitEvent(t.Context(), gitea.ID, push("gitea", "d1", 7, true)))
	ok(t, s.GitEvent(t.Context(), gitea.ID, push("gitea", "d1", 7, true)))
	ok(t, s.GitEvent(t.Context(), gitea.ID, push("gitea", "d2", 7, true)))
	want(t, s.GitEvent(t.Context(), gitea.ID, push("gitea", "d3", 8, true)), "forbidden")
	for _, k := range []string{i.Key, j.Key} {
		if d := must(s.Issue(t.Context(), a, k))(t); len(d.Commits) != 1 {
			t.Fatalf("%s has %d commits", k, len(d.Commits))
		}
	}
	if d := must(s.Issue(t.Context(), b, i.Key))(t); len(d.Commits) != 0 {
		t.Fatal("commits of a private repository leaked")
	}
	if r := must(s.Search(t.Context(), b, sha[:10], "", false))(t); len(r.Commits) != 0 {
		t.Fatal("search leaked a private commit")
	}
	if feed := must(s.GitFeed(t.Context(), b, "AEGO"))(t); len(feed) != 0 {
		t.Fatal("the feed leaked a private commit")
	}
	if l := must(s.Repositories(t.Context(), b, "AEGO"))(t); len(l) != 0 {
		t.Fatal("a private repository leaked")
	}
	review := must(s.Statuses(t.Context(), a, "AEGO"))(t)[3]
	ok(t, s.SetPullRules(t.Context(), a, "AEGO", service.PullRules{Opened: &review.ID}))
	ok(t, s.GitEvent(t.Context(), github.ID, githost.Event{Provider: "github", Delivery: "p1", Kind: "pull_request", Remote: 9, Pull: &githost.Pull{Number: 4, Title: "Fix flicker", URL: "https://github.com/x/y/pull/4", State: "open", Author: "me", Branch: "fix/AEGO-1-flicker"}}))
	ok(t, s.GitEvent(t.Context(), github.ID, githost.Event{Provider: "github", Delivery: "c1", Kind: "checks", Remote: 9, Checks: &githost.Checks{Branch: "fix/AEGO-1-flicker", State: "success"}}))
	d := must(s.Issue(t.Context(), b, i.Key))(t)
	if len(d.Pulls) != 1 || d.Pulls[0].Checks != "success" || d.Group != "review" {
		t.Fatalf("%+v %s", d.Pulls, d.Group)
	}
}

func analysed(t *testing.T, s *service.Service, a *service.Actor, public bool) (service.Receipt, uuidT) {
	t.Helper()
	testkit.Project(t, s, a, "AEGO", public)
	must(s.ChangeCodex(t.Context(), a, "", func(c *service.CodexSettings) { c.Connected = true }))(t)
	p := must(s.Policy(t.Context(), a, "AEGO"))(t).Policy
	p.Mode = "auto"
	must(s.SetPolicy(t.Context(), a, "AEGO", p))(t)
	r := must(s.SubmitReport(t.Context(), a, "AEGO", service.SubmitReport{Text: "sprites vanish after resize"}))(t)
	an, err := s.Queries().LatestAnalysis(t.Context(), must(s.Card(t.Context(), a, r.Key))(t).ID)
	ok(t, err)
	return r, an.ID
}

func draft() *domain.Draft {
	return &domain.Draft{Format: 1, Title: "Sprites vanish after a resize", Type: "bug", Summary: "The author says sprites vanish.", Priority: "normal", PriorityReason: "Reach is unknown", Severity: "major",
		Estimate: &domain.Estimate{Scope: "investigation", Min: 30, Likely: 60, Max: 120, Confidence: "low", Reason: "must be reproduced"}, Checklist: []string{"Check a reopened scene"}}
}

func TestT66Analysis(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	r, id := analysed(t, s, a, false)
	task := must(s.StartAnalysis(t.Context(), id))(t)
	if task.Skip != "" || task.Wait != 0 {
		t.Fatalf("%+v", task)
	}
	c := must(s.Card(t.Context(), a, r.Key))(t)
	must(s.SetPriority(t.Context(), a, r.Key, service.SetPriority{Version: c.Version, Priority: "low"}))(t)
	ok(t, s.FinishAnalysis(t.Context(), id, service.Outcome{State: "ready", Draft: draft()}))
	d := must(s.Issue(t.Context(), a, r.Key))(t)
	if d.Priority != "low" || d.Title != "Sprites vanish after a resize" || d.Estimate == nil || d.Intake != "pending" || d.SourceText != "sprites vanish after resize" || len(d.Checklist) != 1 {
		t.Fatalf("%+v", d)
	}
	must(s.UpdateItem(t.Context(), a, d.Checklist[0].ID, service.UpdateItem{Deleted: ptr(true)}))(t)
	v := must(s.Analysis(t.Context(), a, r.Key))(t)
	if v.State != "ready" || !domain.In(v.Offered, "priority") || domain.In(v.Offered, "title") {
		t.Fatalf("%+v", v)
	}
	must(s.RerunAnalysis(t.Context(), a, r.Key))(t)
	an, err := s.Queries().LatestAnalysis(t.Context(), d.ID)
	ok(t, err)
	must(s.StartAnalysis(t.Context(), an.ID))(t)
	ok(t, s.FinishAnalysis(t.Context(), id, service.Outcome{State: "ready", Draft: &domain.Draft{Format: 1, Title: "Outdated", Type: "bug", Summary: "x", Priority: "urgent"}}))
	ok(t, s.FinishAnalysis(t.Context(), an.ID, service.Outcome{State: "ready", Draft: draft()}))
	d = must(s.Issue(t.Context(), a, r.Key))(t)
	if d.Title == "Outdated" || len(d.Checklist) != 0 {
		t.Fatalf("%+v", d)
	}
	must(s.RevertField(t.Context(), a, r.Key, "title", d.Version))(t)
	if d = must(s.Issue(t.Context(), a, r.Key))(t); d.Title == draft().Title {
		t.Fatal(d.Title)
	}
}

func TestT67PrivateCode(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "reader")
	r, id := analysed(t, s, a, true)
	repo := must(s.ConnectRepository(t.Context(), a, "AEGO", service.RepositoryInput{URL: "https://git.test/a/b"}))(t)
	ok(t, s.RepositoryFacts(t.Context(), repo.ID, 5, true, "main"))
	must(s.StartAnalysis(t.Context(), id))(t)
	note := &domain.CodeNote{Summary: "CANARY", Priority: "high", PriorityReason: "CANARY", CodeStatus: "reviewed", Estimate: &domain.Estimate{Scope: "delivery", Min: 60, Likely: 90, Max: 120, Confidence: "high", Reason: "CANARY"}, Evidence: []domain.Evidence{{Path: "CANARY.go", Start: 1, End: 2}}}
	ok(t, s.FinishAnalysis(t.Context(), id, service.Outcome{State: "ready", Draft: draft(), Note: note, SHA: strings.Repeat("a", 40)}))
	for _, v := range []any{must(s.Issue(t.Context(), b, r.Key))(t), must(s.Analysis(t.Context(), b, r.Key))(t), must(s.Activity(t.Context(), b, r.Key, 0, 50))(t)} {
		text, err := json.Marshal(v)
		ok(t, err)
		if strings.Contains(string(text), "CANARY") || strings.Contains(string(text), "git.test") {
			t.Fatalf("private code leaked: %s", text)
		}
	}
	if d := must(s.Issue(t.Context(), b, r.Key))(t); d.Priority != "high" {
		t.Fatal("the scalar priority may be shown")
	}
	if v := must(s.Analysis(t.Context(), a, r.Key))(t); v.Note == nil || v.Note.Evidence[0].URL == "" {
		t.Fatalf("%+v", v)
	}
}

func TestT73T74Mail(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "author")
	testkit.Project(t, s, a, "AEGO", true)
	must(s.SetMailRoute(t.Context(), a, "AEGO", service.MailRoute{Address: "aego@mail.test", AcceptReports: true, AcceptReplies: true, Send: true}))(t)
	letter := service.Inbound{Mailbox: "INBOX", Validity: 1, UID: 1, From: "author@example.test", To: []string{"aego@mail.test"}, MessageID: "<1@x>", Text: "Mail report", Trusted: true}
	if st := must(s.Receive(t.Context(), letter))(t); st != "posted" {
		t.Fatal(st)
	}
	letter.Validity, letter.UID = 2, 9
	if st := must(s.Receive(t.Context(), letter))(t); st != "repeated" {
		t.Fatal(st)
	}
	fake := service.Inbound{Mailbox: "INBOX", Validity: 2, UID: 10, From: "author@example.test", To: []string{"aego@mail.test"}, MessageID: "<2@x>", Text: "Spoofed"}
	if st := must(s.Receive(t.Context(), fake))(t); st != "draft" {
		t.Fatal(st)
	}
	auto := service.Inbound{Mailbox: "INBOX", Validity: 2, UID: 11, From: "author@example.test", To: []string{"aego@mail.test"}, MessageID: "<3@x>", Text: "Away", Automatic: true, Trusted: true}
	if st := must(s.Receive(t.Context(), auto))(t); st != "ignored" {
		t.Fatal(st)
	}
	drafts := must(s.Drafts(t.Context(), b))(t)
	if len(drafts) != 1 {
		t.Fatalf("%d drafts", len(drafts))
	}
	want(t, s.DecideDraft(t.Context(), a, drafts[0].ID, true), "not_found")
	ok(t, s.DecideDraft(t.Context(), b, drafts[0].ID, true))
	if q := must(s.Triage(t.Context(), a, "", service.Filter{}))(t); len(q.Items) != 2 {
		t.Fatalf("%d reports", len(q.Items))
	}
}

func TestChatActions(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	must(s.GrantAdmin(t.Context(), "github", "id-owner", ""))(t)
	a.User.IsAdmin = true
	testkit.Project(t, s, a, "AEGO", false)
	p := must(s.Policy(t.Context(), a, "AEGO"))(t).Policy
	p.Mode = "auto"
	must(s.SetPolicy(t.Context(), a, "AEGO", p))(t)
	sent := must(s.Say(t.Context(), a, service.ChatInput{Text: "add two issues"}))(t)
	task := must(s.StartChat(t.Context(), sent.Reply))(t)
	if len(task.Places) != 1 || len(task.History) != 1 {
		t.Fatalf("%+v", task)
	}
	ok(t, s.FinishChat(t.Context(), task, service.ChatReply{Reply: "done", Actions: []service.ChatAction{{Kind: "create_issue", Project: "AEGO", Title: "One"}, {Kind: "create_issue", Project: "NOPE", Title: "Two"},
		{Kind: "create_tree", Project: "AEGO", Tree: []service.TreeNode{{Ref: "e", Type: "epic", Title: "E"}, {Ref: "t", Parent: "e", Type: "task", Title: "T"}}}}}, 1, 1))
	m := must(s.Message(t.Context(), a, sent.Reply))(t)
	if m.Actions[0].Result != "AEGO-1" || m.Actions[1].State != "failed" || m.Actions[2].State != "offered" {
		t.Fatalf("%+v", m.Actions)
	}
	m = must(s.ChatDecision(t.Context(), a, sent.Reply, 2, "apply"))(t)
	if m.Actions[2].Result != "AEGO-2" {
		t.Fatalf("%+v", m.Actions[2])
	}
	must(s.ChatDecision(t.Context(), a, sent.Reply, 0, "undo"))(t)
	if d := must(s.Issue(t.Context(), a, "AEGO-1"))(t); d.ClosedAt == nil {
		t.Fatal("undo must close the issue")
	}
}

func TestReviseAnswers(t *testing.T) {
	s := testkit.Service(t)
	ctx := t.Context()
	a := testkit.User(t, s, "owner")
	r, id := analysed(t, s, a, true)
	must(s.StartAnalysis(ctx, id))(t)
	initial := draft()
	initial.Questions = []string{"Which platform?", "Which release?"}
	ok(t, s.FinishAnalysis(ctx, id, service.Outcome{State: "ready", Draft: initial}))
	i := must(s.Issue(ctx, a, r.Key))(t)
	v := must(s.Analysis(ctx, a, r.Key))(t)
	in := service.ReviseIssue{Revision: v.Revision, Version: i.Version, Answers: []string{"", "1.2"}, Message: "Mention the release"}
	if _, err := s.ReviseAnalysis(ctx, a, r.Key, in); err == nil {
		t.Fatal("missing public consent")
	}
	in.ConfirmPublic = true
	in.Revision++
	if _, err := s.ReviseAnalysis(ctx, a, r.Key, in); err == nil {
		t.Fatal("stale questions accepted")
	}
	in.Revision--
	must(s.ReviseAnalysis(ctx, a, r.Key, in))(t)
	v = must(s.Analysis(ctx, a, r.Key))(t)
	if v.Feedback == nil || len(v.Feedback.Answers) != 1 || v.Feedback.Answers[0].Question != "Which release?" || v.Feedback.Answers[0].Answer != "1.2" || len(v.Feedback.Open) != 1 {
		t.Fatalf("wrong mapping: %+v", v.Feedback)
	}
	if _, err := s.ReviseAnalysis(ctx, a, r.Key, in); err == nil {
		t.Fatal("duplicate revision accepted")
	}
	an := must(s.Queries().LatestAnalysis(ctx, i.ID))(t)
	must(s.StartAnalysis(ctx, an.ID))(t)
	must(s.SetPriority(ctx, a, r.Key, service.SetPriority{Version: i.Version, Priority: "low"}))(t)
	d := draft()
	d.Summary = "An outdated summary"
	ok(t, s.FinishAnalysis(ctx, an.ID, service.Outcome{State: "ready", Draft: d}))
	after := must(s.Issue(ctx, a, r.Key))(t)
	if after.Body != i.Body || after.Priority != "low" {
		t.Fatal("overwrote a concurrent edit")
	}
}

func TestIdeaPlanReview(t *testing.T) {
	ctx := t.Context()
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	must(s.GrantAdmin(ctx, "github", "id-owner", ""))(t)
	a.User.IsAdmin = true
	for _, key := range []string{"INF", "CL"} {
		testkit.Project(t, s, a, key, key == "CL")
		policy := must(s.Policy(ctx, a, key))(t).Policy
		policy.Mode = "auto"
		must(s.SetPolicy(ctx, a, key, policy))(t)
	}
	idea := must(s.CreateIdea(ctx, a, service.IdeaInput{Title: ptr("Sync events")}))(t)
	thread := must(s.PlanIdea(ctx, a, idea.ID, idea.Version))(t)
	if thread != must(s.PlanIdea(ctx, a, idea.ID, idea.Version))(t) {
		t.Fatal("duplicate conversation")
	}
	reply := must(s.Queries().LatestReply(ctx, thread))(t)
	task := must(s.StartChat(ctx, reply))(t)
	if !task.Planning {
		t.Fatal("expected preview")
	}
	ok(t, s.FinishChat(ctx, task, service.ChatReply{Reply: "two projects", Actions: []service.ChatAction{
		{Kind: "create_issue", Project: "INF", Type: "task", Title: "Prepare feed"},
		{Kind: "create_tree", Project: "CL", Tree: []service.TreeNode{{Ref: "e", Type: "epic", Title: "Import events"}, {Ref: "t", Parent: "e", Type: "task", Title: "Show events"}}},
	}}, 1, 1))
	want(t, s.ApplyIdeaPlan(ctx, a, thread, reply, false), "confirm_required")
	if n := len(must(s.Issues(ctx, a, service.Filter{}))(t).Items); n != 0 {
		t.Fatalf("partial publication: %d", n)
	}
	for range 2 {
		ok(t, s.ApplyIdeaPlan(ctx, a, thread, reply, true))
	}
	if n := len(must(s.Issues(ctx, a, service.Filter{}))(t).Items); n != 3 {
		t.Fatalf("created %d issues", n)
	}
	m := must(s.Message(ctx, a, reply))(t)
	if m.Actions[0].Result != "INF-1" || m.Actions[1].Result != "CL-1" || len(m.Actions[1].Children) != 1 || m.Actions[1].Children[0] != "CL-2" || must(s.Idea(ctx, a, idea.ID))(t).State != "done" {
		t.Fatalf("%+v", m.Actions)
	}
}

func TestChatQueue(t *testing.T) {
	ctx := t.Context()
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	must(s.GrantAdmin(ctx, "github", "id-owner", ""))(t)
	a.User.IsAdmin = true
	one := must(s.Say(ctx, a, service.ChatInput{Text: "one"}))(t)
	two := must(s.Say(ctx, a, service.ChatInput{Text: "two", Thread: &one.Thread}))(t)
	three := must(s.Say(ctx, a, service.ChatInput{Text: "three", Thread: &one.Thread}))(t)
	other := must(s.Say(ctx, a, service.ChatInput{Text: "independent"}))(t)
	check := func(msg service.ChatSent, want bool) {
		t.Helper()
		var found bool
		ok(t, s.Pool().QueryRow(ctx, "select exists(select 1 from jobs where kind=$1 and key=$2)", service.JobChat, msg.Reply.String()).Scan(&found))
		if found != want {
			t.Fatalf("job %s exists=%t, want %t", msg.Reply, found, want)
		}
	}
	check(one, true)
	check(two, false)
	check(three, false)
	check(other, true)
	if m := must(s.Message(ctx, a, three.Reply))(t); m.QueuePosition != 2 {
		t.Fatalf("message position: %d", m.QueuePosition)
	}
	if _, err := s.StartChat(ctx, two.Reply); err == nil {
		t.Fatal("started a queued reply early")
	}
	_, list, err := s.Thread(ctx, a, one.Thread)
	ok(t, err)
	if len(list) != 6 || list[1].QueuePosition != 0 || list[3].QueuePosition != 1 || list[5].QueuePosition != 2 {
		t.Fatalf("positions: %+v", list)
	}
	first := must(s.StartChat(ctx, one.Reply))(t)
	if first.Last != "one" || len(first.History) != 1 {
		t.Fatalf("future context: %+v", first.History)
	}
	ok(t, s.FinishChat(ctx, first, service.ChatReply{Reply: "answer"}, 1, 1))
	check(two, true)
	check(three, false)
	second := must(s.StartChat(ctx, two.Reply))(t)
	if second.Last != "two" || len(second.History) != 3 || second.History[1].Text != "answer" {
		t.Fatalf("context: %+v", second.History)
	}
	ok(t, s.FailChat(ctx, two.Reply, "timeout"))
	ok(t, s.FailChat(ctx, one.Reply, "late duplicate"))
	check(three, true)
	third := must(s.StartChat(ctx, three.Reply))(t)
	if third.Last != "three" || len(third.History) != 4 {
		t.Fatalf("context after failure: %+v", third.History)
	}
	ok(t, s.FinishChat(ctx, third, service.ChatReply{Reply: "last"}, 1, 1))
	_, list, err = s.Thread(ctx, a, one.Thread)
	ok(t, err)
	if list[1].State != "done" || list[3].State != "failed" || list[5].Text != "last" {
		t.Fatalf("final messages: %+v", list)
	}
}

func TestAgentMilestones(t *testing.T) {
	s := testkit.Service(t)
	ctx := t.Context()
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "dev")
	testkit.Project(t, s, a, "APP", false)
	testkit.Member(t, s, a, "APP", "dev", "member")
	agent := service.As(*a.User, domain.SourceMCP)
	testkit.Issue(t, s, a, "APP", service.CreateIssue{})
	i := testkit.Issue(t, s, agent, "APP", service.CreateIssue{Assignee: "dev"})
	for _, group := range []string{"in_progress", "review", "testing"} {
		i.Version = must(s.Move(ctx, agent, i.Key, service.Move{Group: group, Version: i.Version}))(t).Version
	}
	must(s.AddComment(ctx, agent, i.Key, service.AddComment{Body: "progress"}))(t)
	deliver(t, s)
	r, n, err := s.Notifications(ctx, a, 0)
	ok(t, err)
	if len(r) != 2 || n != 2 || r[0].Get("to_group") != "testing" || r[1].Get("change") != "created" || !r[1].Agent() {
		t.Fatalf("%+v", r)
	}
	ok(t, s.ReadVisible(ctx, b, []int64{r[1].ID}))
	ok(t, s.ReadVisible(ctx, a, []int64{r[0].ID}))
	r, n, err = s.Notifications(ctx, a, 0)
	ok(t, err)
	if n != 1 || !r[0].Read || r[1].Read {
		t.Fatal("incorrect read state")
	}
	other, _, err := s.Notifications(ctx, b, 0)
	ok(t, err)
	if len(other) < 2 || !other[0].Agent() {
		t.Fatal("other agent")
	}
}

func TestCountersMatchTriageQueue(t *testing.T) {
	ctx := t.Context()
	s := testkit.Service(t)
	owner, other := testkit.User(t, s, "owner"), testkit.User(t, s, "other")
	for _, project := range []string{"AEGO", "TERN"} {
		testkit.Project(t, s, owner, project, true)
	}
	testkit.Project(t, s, other, "TEST", true)
	check := func(a *service.Actor, want int64) {
		t.Helper()
		n := must(s.Counters(ctx, a))(t).Triage
		q := must(s.Triage(ctx, a, "", service.Filter{}))(t)
		if n != want || int(n) != len(q.Items)+len(q.Complaints) {
			t.Fatalf("%s: %d pending, %d complaints, counter %d, want %d", a.User.Login, len(q.Items), len(q.Complaints), n, want)
		}
	}
	check(owner, 0)
	one := must(s.SubmitReport(ctx, other, "AEGO", service.SubmitReport{Text: "First report"}))(t)
	two := must(s.SubmitReport(ctx, other, "TERN", service.SubmitReport{Text: "Second report"}))(t)
	must(s.SubmitReport(ctx, owner, "TEST", service.SubmitReport{Text: "Different owner"}))(t)
	held := must(s.SubmitReport(ctx, other, "AEGO", service.SubmitReport{Text: "https://a.test https://b.test https://c.test https://d.test https://e.test"}))(t)
	if held.Intake != "held" {
		t.Fatal("expected a quarantined report")
	}
	deliver(t, s)
	check(owner, 2)
	check(other, 1)
	must(s.TriageIssue(ctx, owner, one.Key, service.TriageInput{Action: "accept", Version: one.Version, Severity: "major"}))(t)
	check(owner, 1)
	must(s.TriageIssue(ctx, owner, two.Key, service.TriageInput{Action: "decline", Version: two.Version, Note: "Not applicable"}))(t)
	check(owner, 0)
	if must(s.Counters(ctx, owner))(t).Unread == 0 {
		t.Fatal("expected independent unread notifications")
	}
	ok(t, s.Complain(ctx, other, service.Complaint{Issue: one.Key, Reason: "Wrong content"}))
	check(owner, 1)
	latest := must(s.Issue(ctx, owner, one.Key))(t)
	must(s.TriageIssue(ctx, owner, one.Key, service.TriageInput{Action: "hide", Version: latest.Version, Note: "Moderation"}))(t)
	check(owner, 0)
	var count int
	ok(t, s.Pool().QueryRow(ctx, `select count(*) from outbox where kind='triage' and user_id=$1
		and project_id is null and issue_id is null and data='{}'::jsonb`, owner.User.ID).Scan(&count))
	if count != 2 {
		t.Fatalf("expected two private queue refreshes, got %d", count)
	}
}
