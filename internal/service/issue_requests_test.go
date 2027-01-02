package service_test

import (
	"github.com/google/uuid"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
	"testing"
)

func TestRequestAuthorizationAndRejection(t *testing.T) {
	s, a := chatProject(t)
	ctx := t.Context()
	for _, mode := range []string{"read", "expired", "skip", "error"} {
		scopes := service.IssueRequestScopes()
		if mode == "read" {
			scopes = []string{service.ScopeIssuesRead}
		}
		tok := must(s.CreateToken(ctx, a, service.TokenInput{Name: mode, Kind: "mcp", Scopes: scopes, Projects: []string{"AEGO"}, Networks: []string{"127.0.0.1/32"}, Days: 1}))(t)
		user := must(s.AgentActor(ctx, tok.Secret, "127.0.0.1"))(t)
		user.Key = uuid.New()
		sent, err := s.RequestIssue(ctx, user, "AEGO", "test "+mode)
		if mode == "read" {
			if err == nil {
				t.Fatal("read-only request")
			}
			continue
		}
		ok(t, err)
		if mode == "expired" {
			_, err := s.Pool().Exec(ctx, "update api_tokens set expires_at=now()-interval '1 minute' where id=$1", tok.ID)
			ok(t, err)
		}
		task := must(s.StartChat(ctx, sent.Reply))(t)
		if mode == "skip" {
			ok(t, s.FinishChat(ctx, task, service.ChatReply{Actions: []service.ChatAction{{Title: "No", Project: "AEGO", Kind: "create_issue", Careful: true}}}, 1, 2))
			must(s.ChatDecision(ctx, a, sent.Reply, 0, "skip"))(t)
			must(s.ChatDecision(ctx, a, sent.Reply, 0, "apply"))(t)
			if must(s.IssueRequest(ctx, user, user.Key))(t).State != "skipped" {
				t.Fatal("decision forgotten")
			}
		} else if mode == "expired" {
			if _, err := s.IssueRequest(ctx, user, user.Key); err == nil {
				t.Fatal("expired grant could still poll")
			}
			if msg := must(s.Message(ctx, a, sent.Reply))(t); msg.State != "failed" {
				t.Fatal(msg.State)
			}
		} else {
			if mode == "error" {
				ok(t, s.FailChat(ctx, sent.Reply, "test failure"))
			}
			if must(s.IssueRequest(ctx, user, user.Key))(t).State != "failed" {
				t.Fatal("silent failure")
			}
		}
		if _, err := s.Card(ctx, a, "AEGO-1"); err == nil {
			t.Fatal("unexpected creation")
		}
	}
}

func TestConfirmRequest(t *testing.T) {
	s, owner := chatProject(t)
	ctx := t.Context()
	newAgent := func(name string) *service.Actor {
		token := must(s.CreateToken(ctx, owner, service.TokenInput{Name: name, Kind: "mcp", Scopes: service.IssueRequestScopes(), Projects: []string{"AEGO"}, Networks: []string{"127.0.0.1/32"}, Days: 2}))(t)
		return must(s.AgentActor(ctx, token.Secret, "127.0.0.1"))(t)
	}
	for _, mode := range []string{"codex", "claude", "opencode", "race", "changed", "skip", "careful", "expired", "revoked", "superseded"} {
		t.Run(mode, func(t *testing.T) {
			a := newAgent(mode)
			a.Key = uuid.New()
			id := a.Key
			sent := must(s.RequestIssue(ctx, a, "AEGO", "Assign "+mode+" to owner, Documentation, P2, 10–25 min"))(t)
			task := must(s.StartChat(ctx, sent.Reply))(t)
			task.Settings.ChatDirect = false
			act := service.ChatAction{Kind: "create_issue", Project: "AEGO", Type: "task", Title: mode, Body: "## DoD\nChecked", Checklist: []string{"Check the issue"}, Assignee: "owner", Labels: []string{"Documentation"}, Priority: "normal", Estimate: &domain.Estimate{Min: 10, Likely: 15, Max: 25, Reason: "sample"}, Careful: mode == "careful"}
			ok(t, s.FinishChat(ctx, task, service.ChatReply{Reply: "Review", Actions: []service.ChatAction{act}}, 1, 2))
			draft := must(s.IssueRequest(ctx, a, id))(t)
			if draft.State != "confirmation" || draft.Proposal == nil || draft.Proposal.Title != mode || draft.Reason == "" || draft.CanConfirm == act.Careful {
				t.Fatal(draft)
			}
			a.Key = uuid.New()
			in := service.ConfirmIssueRequest{Original: id, Revision: draft.Revision, Verified: true}
			reject := func(agent *service.Actor, input service.ConfirmIssueRequest) {
				t.Helper()
				if _, err := s.ConfirmIssueRequest(ctx, agent, input); err == nil {
					t.Fatal("confirmed invalid request")
				}
			}
			switch mode {
			case "careful":
				in.Revision = "ignored"
				reject(a, in)
				if must(s.ChatDecision(ctx, owner, sent.Reply, 0, "apply"))(t).Actions[0].State != "done" {
					t.Fatal("manual approval failed")
				}
				return
			case "superseded":
				must(s.Say(ctx, owner, service.ChatInput{Thread: &sent.Thread, Text: "Use a different title"}))(t)
				reject(a, in)
				return
			case "skip":
				must(s.ChatDecision(ctx, owner, sent.Reply, 0, "skip"))(t)
				reject(a, in)
				return
			case "changed":
				_, err := s.Pool().Exec(ctx, "update chat_messages set actions=jsonb_set(actions,'{0,title}',to_jsonb('updated'::text)) where id=$1", sent.Reply)
				ok(t, err)
				reject(a, in)
				return
			case "expired", "revoked":
				_, err := s.Pool().Exec(ctx, "update api_tokens set expires_at=now()-interval '1 minute' where id=$1", a.Grant.ID)
				if mode == "revoked" {
					_, err = s.Pool().Exec(ctx, "update api_tokens set expires_at=now()+interval '1 day',revoked_at=now() where id=$1", a.Grant.ID)
				}
				ok(t, err)
				reject(a, in)
				return
			case "codex":
				wrong := newAgent("second")
				wrong.Key = uuid.New()
				reject(wrong, in)
				other := *a
				other.IP = "192.0.2.1"
				reject(&other, in)
				unchecked := in
				unchecked.Verified = false
				reject(a, unchecked)
			}
			race := make(chan error, 1)
			if mode == "race" {
				go func() { _, err := s.ChatDecision(ctx, owner, sent.Reply, 0, "apply"); race <- err }()
			}
			res := must(s.ConfirmIssueRequest(ctx, a, in))(t)
			if mode == "race" {
				ok(t, <-race)
			}
			if res.State != "created" || res.Issue == "" || must(s.ConfirmIssueRequest(ctx, a, in))(t).Issue != res.Issue || must(s.IssueRequest(ctx, a, id))(t).Issue != res.Issue {
				t.Fatal(res)
			}
			d := must(s.Issue(ctx, a, res.Issue))(t)
			if d.Title != mode || len(d.Labels) != 1 || d.Labels[0].Name != "Documentation" || d.Estimate == nil || d.Estimate.Likely != 15 || d.Assignee != "owner" || d.Priority != "normal" {
				t.Fatal(d)
			}
			var count int
			ok(t, s.Pool().QueryRow(ctx, "select count(*) from issues where title=$1", mode).Scan(&count))
			if count != 1 {
				t.Fatal(count)
			}
		})
	}
}
