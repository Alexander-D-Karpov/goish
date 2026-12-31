package service_test

import (
	"testing"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestT40Columns(t *testing.T) {
	s := testkit.Service(t)
	ctx, a := t.Context(), testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	extra := must(s.CreateStatus(ctx, a, "AEGO", service.StatusInput{Name: "Pairing", Group: "in_progress"}))(t)
	groups := map[string]int{}
	columns := must(s.Statuses(ctx, a, "AEGO"))(t)
	first := columns[0]
	for _, c := range columns {
		groups[c.Grp]++
		if c.Grp == "in_progress" && c.ID != extra.ID {
			first = c
		}
	}
	if groups["in_progress"] != 2 {
		t.Fatal(groups)
	}
	i := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Group: "todo", Assignee: "owner"})
	_, err := s.Move(ctx, a, i.Key, service.Move{Version: i.Version, Group: "in_progress", SourceView: "personal"})
	want(t, err, "choose_column")
	must(s.Move(ctx, a, i.Key, service.Move{Version: i.Version, StatusID: &extra.ID, SourceView: "personal"}))(t)
	if err := s.DeleteStatus(ctx, a, "AEGO", extra.ID, nil); err == nil {
		t.Fatal("a column with issues needs a place for them")
	}
	ok(t, s.DeleteStatus(ctx, a, "AEGO", extra.ID, &first.ID))
	if d := must(s.Issue(ctx, a, i.Key))(t); *d.StatusID != first.ID {
		t.Fatal("the issue is lost", d.Status)
	}
	if err := s.DeleteStatus(ctx, a, "AEGO", first.ID, &columns[0].ID); err == nil {
		t.Fatal("the last column of a group must stay")
	}
}

func TestT78T79StoryProgress(t *testing.T) {
	s := testkit.Service(t)
	ctx, a := t.Context(), testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	hours := func(h int32) *domain.Estimate { return &domain.Estimate{Min: h * 60, Likely: h * 60, Max: h * 60} }
	story := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Type: "story", Title: "Story", Estimate: hours(8)})
	criterion := must(s.AddCriterion(ctx, a, story.Key, "it works"))(t)
	one := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "One", Parent: story.Key, Estimate: hours(2)})
	two := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "Two", Parent: story.Key, Estimate: hours(3)})
	check := func(all, left int64, done int) {
		t.Helper()
		p := must(s.Tree(ctx, a, story.Key))(t).Progress
		if p.Estimate.Likely != all*60 || p.Remaining.Likely != left*60 || p.Done != done || p.Total != 2 {
			t.Fatalf("%+v", p)
		}
	}
	check(5, 5, 0)
	m := must(s.Move(ctx, a, one.Key, service.Move{Version: one.Version, Group: "done"}))(t)
	check(5, 3, 1)
	m = must(s.Move(ctx, a, one.Key, service.Move{Version: m.Version, Group: "todo"}))(t)
	check(5, 5, 0)
	must(s.Move(ctx, a, one.Key, service.Move{Version: m.Version, Group: "done"}))(t)
	must(s.Move(ctx, a, two.Key, service.Move{Version: two.Version, Group: "done"}))(t)

	finish := func() error {
		d := must(s.Issue(ctx, a, story.Key))(t)
		_, err := s.Move(ctx, a, story.Key, service.Move{Version: d.Version, Group: "done"})
		return err
	}
	want(t, finish(), "unfinished")
	pass := "pass"
	must(s.UpdateCriterion(ctx, a, criterion.ID, service.CriterionInput{Version: criterion.Version, Result: &pass}))(t)
	ok(t, finish())
	d := must(s.Issue(ctx, a, two.Key))(t)
	must(s.Move(ctx, a, two.Key, service.Move{Version: d.Version, Group: "todo"}))(t)
	check(5, 3, 1)
}
