package service_test

import (
	"github.com/google/uuid"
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
