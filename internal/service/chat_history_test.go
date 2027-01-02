package service_test

import (
	"testing"

	"github.com/google/uuid"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestChatHistorySeparatesRequestsBeforeLimit(t *testing.T) {
	s, owner := chatProject(t)
	ctx := t.Context()
	direct := must(s.Say(ctx, owner, service.ChatInput{Text: "Via request_issue? This is a direct chat."}))(t)
	tok := must(s.CreateToken(ctx, owner, service.TokenInput{Name: "local", Kind: "mcp", Scopes: service.IssueRequestScopes(), Projects: []string{"AEGO"}, Networks: []string{"127.0.0.1/32"}, Days: 2}))(t)
	a := must(s.AgentActor(ctx, tok.Secret, "127.0.0.1"))(t)
	var sent service.ChatSent
	for range 51 {
		a.Key = uuid.New()
		sent = must(s.RequestIssue(ctx, a, "AEGO", "A normal looking message"))(t)
	}
	personal := must(s.Threads(ctx, owner, false))(t)
	agents := must(s.Threads(ctx, owner, true))(t)
	if len(personal) != 1 || personal[0].ID != direct.Thread || len(agents) != 50 || agents[0].ID != sent.Thread {
		t.Fatalf("history sizes %d and %d", len(personal), len(agents))
	}
	if _, messages, err := s.Thread(ctx, owner, sent.Thread); err != nil || len(messages) != 2 {
		t.Fatalf("agent link: %v", err)
	}
	other := testkit.User(t, s, "other")
	if _, _, err := s.Thread(ctx, other, sent.Thread); err == nil {
		t.Fatal("another user opened the agent thread")
	}
}
