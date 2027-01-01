package service_test

import (
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
	"testing"
)

func TestDeleteIssue(t *testing.T) {
	s := testkit.Service(t)
	ctx := t.Context()
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "member")
	testkit.Project(t, s, a, "APP", true)
	testkit.Member(t, s, a, "APP", "member", "member")
	i := testkit.Issue(t, s, a, "APP", service.CreateIssue{})
	child := testkit.Issue(t, s, a, "APP", service.CreateIssue{Parent: i.Key, Type: "subtask"})
	other := testkit.Issue(t, s, a, "APP", service.CreateIssue{})
	dup := testkit.Issue(t, s, a, "APP", service.CreateIssue{})
	must(s.Move(ctx, a, dup.Key, service.Move{Version: dup.Version, Group: "done", Resolution: "duplicate", DuplicateOf: i.Key, Confirm: true}))(t)
	must(s.AddLink(ctx, a, i.Key, service.LinkInput{Kind: "blocks", Target: other.Key}))(t)
	must(s.AddComment(ctx, b, i.Key, service.AddComment{Body: "comment"}))(t)
	in := service.DeleteIssue{Version: must(s.Issue(ctx, a, i.Key))(t).Version}
	if s.DeleteIssue(ctx, a, i.Key, in) == nil {
		t.Fatal("missing confirmation")
	}
	in.Confirm = i.Key
	if s.DeleteIssue(ctx, b, i.Key, in) == nil {
		t.Fatal("member")
	}
	in.Version--
	want(t, s.DeleteIssue(ctx, a, i.Key, in), "stale_version")
	in.Version++
	must(s.Archive(ctx, a, "APP", true))(t)
	if s.DeleteIssue(ctx, a, i.Key, in) == nil {
		t.Fatal("archive")
	}
	must(s.Archive(ctx, a, "APP", false))(t)
	ok(t, s.DeleteIssue(ctx, a, i.Key, in))
	if _, err := s.Issue(ctx, a, i.Key); err == nil {
		t.Fatal("still readable")
	}
	if d := must(s.Issue(ctx, a, child.Key))(t); d.ParentKey() != "" || d.Type != "task" {
		t.Fatal("orphan")
	}
	if d := must(s.Issue(ctx, a, other.Key))(t); len(d.Links) != 0 {
		t.Fatal("links")
	}
	if d := must(s.Issue(ctx, a, dup.Key))(t); d.DuplicateOf != "" || d.ClosedAt == nil {
		t.Fatal("duplicate")
	}
	if j := testkit.Issue(t, s, a, "APP", service.CreateIssue{}); j.Key != "APP-5" {
		t.Fatal(j.Key)
	}
}
