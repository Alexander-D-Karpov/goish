package service_test

import (
	"github.com/google/uuid"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
	"testing"
)

func chatProject(t *testing.T) (*service.Service, *service.Actor) {
	t.Helper()
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	must(s.GrantAdmin(t.Context(), "github", "id-owner", ""))(t)
	a.User.IsAdmin = true
	testkit.Project(t, s, a, "AEGO", false)
	p := must(s.Policy(t.Context(), a, "AEGO"))(t).Policy
	p.Mode = "auto"
	must(s.SetPolicy(t.Context(), a, "AEGO", p))(t)
	return s, a
}
func TestChatFields(t *testing.T) {
	s, a := chatProject(t)
	ctx := t.Context()
	l := must(s.EnsureLabel(ctx, a, "AEGO", "Documentation"))(t)
	before := len(must(s.Labels(ctx, a, "AEGO"))(t))
	if must(s.EnsureLabel(ctx, a, "AEGO", "доКументация"))(t).ID != l.ID {
		t.Fatal("duplicate")
	}
	sent := must(s.Say(ctx, a, service.ChatInput{Text: "docs and audio"}))(t)
	task := must(s.StartChat(ctx, sent.Reply))(t)
	actions := []service.ChatAction{
		{Kind: "create_issue", Project: "AEGO", Title: "Docs", Labels: []string{"docs", "Documentation"}, Priority: "high", Estimate: &domain.Estimate{Min: 2, Likely: 7, Max: 20, Reason: "Two examples"}},
		{Kind: "create_issue", Project: "AEGO", Title: "Audio", NewLabel: "Аудио", Careful: true, Priority: "normal", Estimate: &domain.Estimate{Scope: "investigation", Min: 5, Likely: 15, Max: 30, Reason: "Measure latency"}},
	}
	ok(t, s.FinishChat(ctx, task, service.ChatReply{Reply: "two", Actions: actions}, 1, 1))
	m := must(s.Message(ctx, a, sent.Reply))(t)
	if m.Actions[1].State != "offered" || len(must(s.Labels(ctx, a, "AEGO"))(t)) != before {
		t.Fatal("premature change")
	}
	m = must(s.ChatDecision(ctx, a, sent.Reply, 1, "apply"))(t)
	for n, act := range m.Actions {
		c := must(s.Card(ctx, a, act.Result))(t)
		if c.Priority != actions[n].Priority || c.Estimate == nil || c.Estimate.Likely != actions[n].Estimate.Likely || len(c.Labels) != 1 || c.Labels[0].Name != []string{"Documentation", "Аудио"}[n] {
			t.Fatalf("fields %+v", c)
		}
	}
}

func TestChatPeople(t *testing.T) {
	s, a := chatProject(t)
	ctx := t.Context()
	orie := testkit.User(t, s, "orie")
	testkit.User(t, s, "reporter")
	ok(t, s.AddMember(ctx, a, "AEGO", "reporter", "reporter"))
	for n := range 2 {
		sent := must(s.Say(ctx, a, service.ChatInput{Text: "задача на orie, не reporter"}))(t)
		task := must(s.StartChat(ctx, sent.Reply))(t)
		act := service.ChatAction{Kind: "create_issue", Project: "AEGO", Title: "Noise", Assignee: "@Orie", Careful: true}
		ok(t, task.ResolveAssignee(&act))
		if act.AddMember != (n == 0) || act.Assignee != "orie" || *act.PersonID != orie.User.ID {
			t.Fatal(act)
		}
		for _, p := range task.People {
			if p.Login == "reporter" {
				t.Fatal(p)
			}
		}
		ok(t, s.FinishChat(ctx, task, service.ChatReply{Reply: "ok", Actions: []service.ChatAction{act}}, 1, 1))
		if n == 1 {
			ok(t, s.RemoveMember(ctx, a, "AEGO", orie.User.ID))
		}
		if len(must(s.Members(ctx, a, "AEGO"))(t)) > 2 {
			t.Fatal("added before approval")
		}
		m := must(s.ChatDecision(ctx, a, sent.Reply, 0, "apply"))(t)
		if n == 0 {
			if m.Actions[0].State != "done" || must(s.Card(ctx, a, m.Actions[0].Result))(t).Assignee != "orie" {
				t.Fatal(m.Actions)
			}
		} else if m.Actions[0].State != "failed" {
			t.Fatal("lost membership was ignored")
		}
	}
}

func TestIssueRequest(t *testing.T) {
	s, owner := chatProject(t)
	ctx := t.Context()
	testkit.Project(t, s, owner, "TERN", false)
	var previous uuid.UUID
	for n, client := range []string{"codex", "opencode", "claude", "revoked", "wrong project", "clarify"} {
		tok := must(s.CreateToken(ctx, owner, service.TokenInput{Name: client, Kind: "mcp", Scopes: service.IssueRequestScopes(), Projects: []string{"AEGO"}, Networks: []string{"127.0.0.1/32"}, Days: 2}))(t)
		a := must(s.AgentActor(ctx, tok.Secret, "127.0.0.1"))(t)
		if _, err := s.IssueRequest(ctx, a, previous); err == nil {
			t.Fatal("another grant could poll")
		}
		a.Key = uuid.New()
		if _, err := s.RequestIssue(ctx, a, "TERN", "private"); err == nil {
			t.Fatal("escaped project")
		}
		a.Key = uuid.New()
		previous = a.Key
		sent := must(s.RequestIssue(ctx, a, "AEGO", client))(t)
		if sent != must(s.RequestIssue(ctx, a, "AEGO", client))(t) {
			t.Fatal("retry queued a second message")
		}
		if must(s.IssueRequest(ctx, a, a.Key))(t).State != "waiting" {
			t.Fatal("not waiting")
		}
		task := must(s.StartChat(ctx, sent.Reply))(t)
		if !task.Requested || task.Last != client || len(task.Places) != 1 || task.Places[0].Key != "AEGO" || task.Places[0].CanCreateLabel {
			t.Fatal("context")
		}
		act := service.ChatAction{Kind: "create_issue", Project: "AEGO", Title: client, Labels: []string{"Documentation"}, Priority: "normal", Estimate: &domain.Estimate{Min: 10, Likely: 15, Max: 25, Reason: "test"}, Careful: n == 1}
		if n == 3 {
			ok(t, s.RevokeToken(ctx, owner, tok.ID))
		}
		if n == 4 {
			act.Project = "TERN"
		}
		reply := service.ChatReply{Reply: "ready", Actions: []service.ChatAction{act}}
		if n == 5 {
			reply.Actions = nil
		}
		ok(t, s.FinishChat(ctx, task, reply, 2, 3))
		ok(t, s.FinishChat(ctx, task, reply, 2, 3))
		get := func() service.RequestResult { return must(s.IssueRequest(ctx, a, a.Key))(t) }
		if n == 1 {
			if get().State != "confirmation" {
				t.Fatal(get())
			}
			must(s.ChatDecision(ctx, owner, sent.Reply, 0, "apply"))(t)
			must(s.ChatDecision(ctx, owner, sent.Reply, 0, "apply"))(t)
		}
		switch n {
		case 3:
			if _, err := s.IssueRequest(ctx, a, a.Key); err == nil {
				t.Fatal("revoked grant could still poll")
			}
			if m := must(s.Message(ctx, owner, sent.Reply))(t); m.State != "failed" {
				t.Fatal(m.State)
			}
		case 4:
			if get().State != "failed" {
				t.Fatal(get())
			}
		case 5:
			if get().State != "clarification" {
				t.Fatal(get())
			}
		default:
			if got := get(); got.State != "created" || got.Issue != []string{"AEGO-1", "AEGO-2", "AEGO-3"}[n] || must(s.Card(ctx, a, got.Issue))(t).Title != client {
				t.Fatal(got)
			}
			detail := must(s.Issue(ctx, a, get().Issue))(t)
			if len(detail.Labels) != 1 || detail.Labels[0].Name != "Documentation" {
				t.Fatal(detail.Labels)
			}
		}
	}
}

func TestPrepareChatLabels(t *testing.T) {
	project := service.AgentPlace{Labels: []string{"Documentation", "Интерфейс", "Агенты"}, CanCreateLabel: true}
	act := service.ChatAction{Labels: []string{"GoDoc", "docs", "UI"}, NewLabel: "Документация"}
	if err := project.PrepareLabels(&act); err != nil || len(act.Labels) != 2 || act.Labels[0] != "Documentation" || act.Labels[1] != "Интерфейс" || act.NewLabel != "" {
		t.Fatalf("aliases: %+v %v", act, err)
	}
	for _, bad := range []service.ChatAction{{}, {Labels: []string{"missing"}}, {Labels: []string{"docs", "ui", "codex"}, NewLabel: "Переводы"}, {NewLabel: "GO-1/auth"}} {
		if err := project.PrepareLabels(&bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	project.CanCreateLabel = false
	if project.PrepareLabels(&service.ChatAction{NewLabel: "Browser"}) == nil {
		t.Fatal("allowed creating a label without permission")
	}
	if err := project.PrepareLabels(&service.ChatAction{Labels: []string{"UI"}}); err != nil {
		t.Fatal(err)
	}
}
