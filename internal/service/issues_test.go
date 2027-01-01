package service_test

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

type uuidT = uuid.UUID

func TestT07Numbers(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	var wg sync.WaitGroup
	var seen sync.Map
	var bad atomic.Int32
	for range 100 {
		wg.Go(func() {
			r, err := s.CreateIssue(t.Context(), a, "AEGO", service.CreateIssue{Title: "parallel"})
			if _, dup := seen.LoadOrStore(r.Key, true); err != nil || dup {
				bad.Add(1)
			}
		})
	}
	wg.Wait()
	if bad.Load() > 0 {
		t.Fatalf("%d failures", bad.Load())
	}
	k := testkit.With(a, uuid.New())
	first := must(s.CreateIssue(t.Context(), k, "AEGO", service.CreateIssue{Title: "once"}))(t)
	again := must(s.CreateIssue(t.Context(), k, "AEGO", service.CreateIssue{Title: "once"}))(t)
	if first != again || first.Key != "AEGO-101" {
		t.Fatalf("%v %v", first, again)
	}
	_, err := s.CreateIssue(t.Context(), k, "AEGO", service.CreateIssue{Title: "different"})
	want(t, err, "idempotency_mismatch")
}

func TestT08Versions(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "dev")
	testkit.Project(t, s, a, "AEGO", false)
	testkit.Member(t, s, a, "AEGO", "dev", "member")
	i := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{})
	must(s.UpdateIssue(t.Context(), a, i.Key, service.UpdateIssue{Version: i.Version, Body: ptr("first")}))(t)
	_, err := s.UpdateIssue(t.Context(), b, i.Key, service.UpdateIssue{Version: i.Version, Body: ptr("second")})
	want(t, err, "stale_version")
	if d := must(s.Issue(t.Context(), a, i.Key))(t); d.Body != "first" {
		t.Fatal(d.Body)
	}
}

func TestT11CloseAndReopen(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	i := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Type: "bug"})
	k := testkit.With(a, uuid.New())
	closing := service.Move{Version: i.Version, Group: "done", Resolution: "fixed"}
	m := must(s.Move(t.Context(), k, i.Key, closing))(t)
	if *m.Resolution != "fixed" {
		t.Fatal(m)
	}
	open := must(s.Move(t.Context(), a, i.Key, service.Move{Version: m.Version, Group: "todo"}))(t)
	replay := must(s.Move(t.Context(), k, i.Key, closing))(t)
	if replay.Version != m.Version {
		t.Fatal("a repeated command must return the old answer")
	}
	d := must(s.Issue(t.Context(), a, i.Key))(t)
	if d.Version != open.Version || d.ClosedAt != nil || d.Resolution != nil {
		t.Fatalf("%+v", d.Card)
	}
}

func TestT16Plan(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	i := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{})
	ok(t, s.SetPlanItem(t.Context(), a, i.Key, true))
	i = must(s.Claim(t.Context(), a, i.Key, service.Claim{Version: i.Version}))(t)
	count := func() int { return len(must(s.MyTasks(t.Context(), a, service.Filter{}))(t).Items) }
	if count() != 1 {
		t.Fatal("one card expected")
	}
	d := must(s.Issue(t.Context(), a, i.Key))(t)
	must(s.UpdateIssue(t.Context(), a, i.Key, service.UpdateIssue{Version: d.Version, Assignee: domain.Opt[string]{Set: true}}))(t)
	if count() != 1 {
		t.Fatal("a pinned card must stay")
	}
	ok(t, s.SetPlanItem(t.Context(), a, i.Key, false))
	if count() != 0 {
		t.Fatal("the card must leave the plan")
	}
	must(s.Issue(t.Context(), a, i.Key))(t)
}

func column(t *testing.T, b service.Board, group string) []service.Card {
	t.Helper()
	for _, c := range b.Columns {
		if c.Group == group {
			return c.Cards
		}
	}
	t.Fatal(group)
	return nil
}

func keys(cards []service.Card) string {
	out := ""
	for _, c := range cards {
		out += c.Title
	}
	return out
}

func TestT17PersonalOrder(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "dev")
	testkit.Project(t, s, a, "AEGO", false)
	testkit.Member(t, s, a, "AEGO", "dev", "member")
	var refs []service.IssueRef
	for _, name := range []string{"a", "b", "c"} {
		r := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: name, Group: "todo"})
		refs = append(refs, r)
		ok(t, s.SetPlanItem(t.Context(), a, r.Key, true))
		ok(t, s.SetPlanItem(t.Context(), b, r.Key, true))
	}
	must(s.ReorderPlan(t.Context(), a, refs[2].Key, service.Position{Before: &refs[0].ID}))(t)
	mine := func(who *service.Actor) string {
		return keys(column(t, must(s.PersonalBoard(t.Context(), who, "plan", service.Filter{}, false))(t), "todo"))
	}
	if got := mine(a); got != "cab" {
		t.Fatal(got)
	}
	if got := mine(b); got != "abc" {
		t.Fatal(got)
	}
	board, _, err := s.ProjectBoard(t.Context(), a, "AEGO", service.Filter{}, false)
	ok(t, err)
	if got := keys(column(t, board, "todo")); got != "abc" {
		t.Fatal(got)
	}
	moved := must(s.Move(t.Context(), a, refs[1].Key, service.Move{Version: refs[1].Version, Group: "in_progress", SourceView: "personal", PlanPosition: &service.Position{Edge: "first"}}))(t)
	if moved.Group != "in_progress" || moved.PlanVersion == 0 {
		t.Fatalf("%+v", moved)
	}
	if got := mine(b); got != "ac" {
		t.Fatal(got)
	}
}

func TestT19Anchors(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	refs := map[string]service.IssueRef{}
	for _, name := range []string{"a", "b", "c", "d"} {
		refs[name] = testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: name, Group: "todo"})
	}
	id := func(n string) *uuid.UUID { r := refs[n].ID; return &r }
	order := func() string {
		b, _, err := s.ProjectBoard(t.Context(), a, "AEGO", service.Filter{}, false)
		ok(t, err)
		return keys(column(t, b, "todo"))
	}
	must(s.Move(t.Context(), a, refs["d"].Key, service.Move{Version: refs["d"].Version, Position: &service.Position{After: id("a")}}))(t)
	if got := order(); got != "adbc" {
		t.Fatal(got)
	}
	must(s.Move(t.Context(), a, refs["a"].Key, service.Move{Version: refs["a"].Version, Group: "review"}))(t)
	_, err := s.Move(t.Context(), a, refs["c"].Key, service.Move{Version: refs["c"].Version, Position: &service.Position{After: id("a")}})
	want(t, err, "conflict")
	for n := range 40 {
		d := must(s.Issue(t.Context(), a, refs["c"].Key))(t)
		pos := &service.Position{Before: id("b")}
		if n%2 == 1 {
			pos = &service.Position{After: id("b")}
		}
		must(s.Move(t.Context(), a, refs["c"].Key, service.Move{Version: d.Version, Position: pos}))(t)
	}
	if got := order(); got != "dbc" {
		t.Fatal(got)
	}
}

func TestT33ClaimNext(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "dev")
	testkit.Project(t, s, a, "AEGO", false)
	testkit.Member(t, s, a, "AEGO", "dev", "member")
	blocker := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "blocker", Group: "backlog"})
	blocked := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "blocked", Group: "todo", Priority: "urgent"})
	must(s.AddLink(t.Context(), a, blocker.Key, service.LinkInput{Kind: "blocks", Target: blocked.Key}))(t)
	free := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "free", Group: "todo"})
	ka, kb := testkit.With(a, uuid.New()), testkit.With(b, uuid.New())
	got := make([]service.Claimed, 2)
	var wg sync.WaitGroup
	for n, who := range []*service.Actor{ka, kb} {
		wg.Go(func() { got[n], _ = s.ClaimNext(t.Context(), who, service.ClaimNext{Project: "AEGO"}) })
	}
	wg.Wait()
	won := 0
	for n, c := range got {
		if c.Item != nil {
			won++
			if c.Item.Key != free.Key {
				t.Fatal("a blocked issue was taken")
			}
			again := must(s.ClaimNext(t.Context(), []*service.Actor{ka, kb}[n], service.ClaimNext{Project: "AEGO"}))(t)
			if again.Item == nil || again.Item.Key != c.Item.Key {
				t.Fatal("a repeat must return the same issue")
			}
		} else if c.Reason != "empty" {
			t.Fatal(c.Reason)
		}
	}
	if won != 1 {
		t.Fatalf("%d winners", won)
	}
}

func TestT41Limits(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	st := must(s.Statuses(t.Context(), a, "AEGO"))(t)[2]
	must(s.UpdateStatus(t.Context(), a, "AEGO", st.ID, service.StatusInput{Version: st.Version, Name: st.Name, Hue: st.Hue, Limit: ptr(int32(1)), Mode: "block"}))(t)
	var refs []service.IssueRef
	for range 6 {
		refs = append(refs, testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Group: "todo"}))
	}
	var won atomic.Int32
	var wg sync.WaitGroup
	for _, r := range refs {
		wg.Go(func() {
			if _, err := s.Move(t.Context(), a, r.Key, service.Move{Version: r.Version, Group: "in_progress"}); err == nil {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d cards passed the limit", won.Load())
	}
	done := must(s.Issues(t.Context(), a, service.Filter{Projects: []string{"AEGO"}, Groups: []string{"in_progress"}}))(t).Items[0]
	must(s.Move(t.Context(), a, done.Key(), service.Move{Version: done.Version, Group: "review"}))(t)
	var items []service.BatchItem
	for _, r := range refs {
		if r.Key != done.Key() {
			items = append(items, service.BatchItem{Issue: r.Key, Version: r.Version})
		}
	}
	_, err := s.Batch(t.Context(), a, service.BatchChange{Items: items, Group: "in_progress"})
	want(t, err, "batch_failed")
	if n := len(must(s.Issues(t.Context(), a, service.Filter{Projects: []string{"AEGO"}, Groups: []string{"in_progress"}}))(t).Items); n != 0 {
		t.Fatalf("%d cards moved by a failed batch", n)
	}
}

func TestT54Links(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "reader")
	testkit.Project(t, s, a, "AEGO", true)
	testkit.Project(t, s, a, "TERN", false)
	x, y, z := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "x"}), testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "y"}), testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "z"})
	secret := testkit.Issue(t, s, a, "TERN", service.CreateIssue{Title: "secret"})
	l := must(s.AddLink(t.Context(), a, x.Key, service.LinkInput{Kind: "related", Target: y.Key}))(t)
	if same := must(s.AddLink(t.Context(), a, y.Key, service.LinkInput{Kind: "related", Target: x.Key}))(t); same.ID != l.ID {
		t.Fatal("one relation per pair expected")
	}
	for _, key := range []string{x.Key, y.Key} {
		count := 0
		for _, event := range must(s.Activity(t.Context(), a, key, 0, 20))(t) {
			if event.Kind == "linked" {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("%s has %d link events, want one", key, count)
		}
	}
	must(s.AddLink(t.Context(), a, x.Key, service.LinkInput{Kind: "blocks", Target: y.Key}))(t)
	must(s.AddLink(t.Context(), a, y.Key, service.LinkInput{Kind: "blocks", Target: z.Key}))(t)
	_, err := s.AddLink(t.Context(), a, z.Key, service.LinkInput{Kind: "blocks", Target: x.Key})
	want(t, err, "cycle")
	must(s.AddLink(t.Context(), a, x.Key, service.LinkInput{Kind: "related", Target: secret.Key}))(t)
	d := must(s.Issue(t.Context(), b, x.Key))(t)
	for _, k := range d.Links {
		if k.Key == secret.Key {
			t.Fatal("a link to a closed project leaked")
		}
	}
	for _, act := range must(s.Activity(t.Context(), b, x.Key, 0, 50))(t) {
		if act.Get("to") == secret.Key || act.Get("from") == secret.ID.String() || act.Get("to") == secret.ID.String() {
			t.Fatal("history leaked a closed project")
		}
	}
}

func TestT52Resolve(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "reader")
	testkit.Project(t, s, a, "AEGO", true)
	testkit.Project(t, s, a, "TERN", false)
	testkit.Issue(t, s, a, "AEGO", service.CreateIssue{})
	testkit.Issue(t, s, a, "TERN", service.CreateIssue{})
	for _, row := range []struct {
		who           *service.Actor
		text, project string
		state         string
		n             int
	}{
		{a, "aego-1", "", "resolved", 1}, {a, "#AEGO-1", "", "resolved", 1}, {a, "https://issues.test/i/AEGO-1", "", "resolved", 1}, {a, "https://evil.test/i/AEGO-1", "", "not_found", 0},
		{a, "#1", "", "ambiguous", 2}, {b, "1", "", "resolved", 1}, {a, "1", "tern", "resolved", 1}, {b, "1", "tern", "not_found", 0}, {b, "TERN-1", "", "not_found", 0}, {a, "AEGO-99", "", "not_found", 0},
	} {
		r := must(s.Resolve(t.Context(), row.who, row.text, row.project))(t)
		if r.State != row.state || len(r.Items) != row.n {
			t.Errorf("%s in %q: %+v", row.text, row.project, r)
		}
	}
}

func TestT53Checklist(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	i := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{})
	items := must(s.AddChecklist(t.Context(), a, i.Key, []string{"one", "two", "three"}))(t)
	must(s.UpdateItem(t.Context(), a, items[0].ID, service.UpdateItem{Version: items[0].Version, Done: ptr(true)}))(t)
	must(s.UpdateItem(t.Context(), a, items[1].ID, service.UpdateItem{Version: items[1].Version, Done: ptr(true)}))(t)
	must(s.UpdateItem(t.Context(), a, items[1].ID, service.UpdateItem{Version: items[1].Version, Done: ptr(true)}))(t)
	_, err := s.UpdateItem(t.Context(), a, items[1].ID, service.UpdateItem{Version: items[1].Version, Text: ptr("other")})
	want(t, err, "stale_version")
	c := must(s.Card(t.Context(), a, i.Key))(t)
	if c.ChecksDone != 2 || c.ChecksTotal != 3 {
		t.Fatalf("%d of %d", c.ChecksDone, c.ChecksTotal)
	}
}

func TestT59PriorityAndEstimate(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	p := testkit.Project(t, s, a, "AEGO", false)
	i := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{})
	agent := testkit.Token(a, "mcp", service.Grant{Projects: []uuidT{p.ID}, Scopes: []string{service.ScopeIssuesRead, service.ScopeIssuesPriority, service.ScopeIssuesEstimate}})
	_, err := s.SetPriority(t.Context(), agent, i.Key, service.SetPriority{Version: i.Version, Priority: "high"})
	want(t, err, "invalid")
	i = must(s.SetPriority(t.Context(), agent, i.Key, service.SetPriority{Version: i.Version, Priority: "high", Reason: "blocks the release"}))(t)
	_, err = s.SetEstimate(t.Context(), agent, i.Key, service.SetEstimate{Version: i.Version, Estimate: domain.Estimate{Min: 300, Likely: 180, Max: 120, Reason: "x"}})
	want(t, err, "invalid")
	must(s.SetEstimate(t.Context(), agent, i.Key, service.SetEstimate{Version: i.Version, Estimate: domain.Estimate{Min: 120, Likely: 180, Max: 300, Reason: "one place and a test"}}))(t)
	d := must(s.Issue(t.Context(), a, i.Key))(t)
	if d.Priority != "high" || d.Estimate.Likely != 180 || d.Fields["priority"].Source != "mcp" {
		t.Fatalf("%+v", d.Card)
	}
	weak := testkit.Token(a, "mcp", service.Grant{Projects: []uuidT{p.ID}, Scopes: []string{service.ScopeIssuesWrite}})
	_, err = s.CreateIssue(t.Context(), weak, "AEGO", service.CreateIssue{Title: "x", Priority: "urgent"})
	want(t, err, "forbidden")
}

func TestPagesAndCursors(t *testing.T) {
	s := testkit.Service(t)
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "dev")
	testkit.Project(t, s, a, "AEGO", true)
	for n := range 25 {
		testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "n", Priority: domain.Priorities[n%5], Group: "todo"})
	}
	for _, sort := range []string{"", "priority", "due", "created", "activity", "manual"} {
		f := service.Filter{Sort: sort, Limit: 7}
		seen := map[uuidT]bool{}
		for {
			p := must(s.Issues(t.Context(), a, f))(t)
			for _, c := range p.Items {
				if seen[c.ID] {
					t.Fatalf("%s: repeated %s", sort, c.Key())
				}
				seen[c.ID] = true
			}
			if p.Next == "" {
				break
			}
			f.Cursor = p.Next
		}
		if len(seen) != 25 {
			t.Fatalf("%s: %d issues", sort, len(seen))
		}
		_, err := s.Issues(t.Context(), b, f)
		want(t, err, "invalid")
	}
	must(s.Issues(t.Context(), a, service.ParseFilter("q=some&label=x&assignee=me,none&due=week&blocked=no&state=all&min_hours=1&since=2026-01-01&under="+uuid.NewString()+"&analysis=ready&slice=today&sort=relevance")))(t)
	for _, slice := range service.Slices {
		must(s.Issues(t.Context(), a, service.Filter{Slice: slice}))(t)
	}
}
