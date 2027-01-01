package service_test

import (
	"encoding/json"
	"fmt"
	"go.akarpov.ru/goish/internal/githost"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestChatProject(t *testing.T) {
	for _, provider := range []string{githost.GitHub, githost.Gitea} {
		t.Run(provider, func(t *testing.T) {
			var hooks, tests atomic.Int32
			var callback atomic.Value
			const entry = `{"id":51,"full_name":"owner/client","description":"Client","default_branch":"main"}`
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/search/repositories", "/repos/search":
					fmt.Fprintf(w, `{"items":[%s],"data":[%s]}`, entry, entry)
				case "/repos/owner/client":
					fmt.Fprint(w, entry)
				case "/repos/owner/client/branches":
					fmt.Fprint(w, `[{"name":"main"}]`)
				case "/repos/owner/client/readme", "/repos/owner/client/contents/README.md":
					fmt.Fprint(w, `{"content":"Y2xpZW50"}`)
				case "/repos/owner/client/hooks":
					if r.Header.Get("Authorization") != "token install" {
						t.Error("wrong credential")
						return
					}
					if r.Method == http.MethodPost {
						var p struct {
							Config map[string]string `json:"config"`
						}
						if json.NewDecoder(r.Body).Decode(&p) != nil || p.Config["secret"] == "" {
							t.Error("hook missing secret")
							return
						}
						hooks.Add(1)
						callback.Store(p.Config["url"])
						fmt.Fprintf(w, `{"id":5,"active":true,"config":{"url":%q}}`, callback.Load())
					} else if callback.Load() != nil {
						fmt.Fprintf(w, `[{"id":5,"active":true,"config":{"url":%q}}]`, callback.Load())
					} else {
						fmt.Fprint(w, "[]")
					}
				case "/repos/owner/client/hooks/5/pings", "/repos/owner/client/hooks/5/tests":
					if tests.Add(1) == 1 {
						w.WriteHeader(http.StatusBadGateway)
					}
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			ctx := t.Context()
			pool, _ := testkit.Database(t)
			opt := testkit.Options()
			opt.Catalog = githost.NewClient("", "read", "read")
			opt.HookSetup = githost.NewClient("", "install", "install")
			for _, g := range []*githost.Client{opt.Catalog, opt.HookSetup} {
				g.SetBase(provider, server.URL)
			}
			s := service.New(pool, opt, slog.Default(), nil)
			a := testkit.User(t, s, "owner")
			if _, err := s.FindRepositories(ctx, a, provider, "client"); err == nil {
				t.Fatal("non-admin")
			}
			must(s.GrantAdmin(ctx, "github", "id-owner", ""))(t)
			a.User.IsAdmin = true
			testkit.Project(t, s, a, "TAKEN", false)
			hits := must(s.FindRepositories(ctx, a, provider, "client"))(t)
			h := must(s.FindRepositories(ctx, a, provider, hits[0].URL))(t)[0]
			if h.Readme != "client" || len(h.Branches) != 1 {
				t.Fatal("incomplete preview")
			}
			propose := func(key string) service.ChatSent {
				sent := must(s.Say(ctx, a, service.ChatInput{Text: "connect repository"}))(t)
				task := must(s.StartChat(ctx, sent.Reply))(t)
				ok(t, s.FinishChat(ctx, task, service.ChatReply{Reply: "confirm", Actions: []service.ChatAction{{Kind: "create_project", Project: key, Title: "Client", Visibility: "private", Repository: h.URL, RemoteID: h.ID}}}, 1, 1))
				return sent
			}
			skipped := propose("CC")
			must(s.ChatDecision(ctx, a, skipped.Reply, 0, "skip"))(t)
			if _, err := s.Project(ctx, a, "CC"); err == nil || hooks.Load() > 0 {
				t.Fatal("created on skip")
			}
			if must(s.ChatDecision(ctx, a, propose("TAKEN").Reply, 0, "apply"))(t).Actions[0].State != "failed" {
				t.Fatal("occupied")
			}
			sent := propose("CC")
			first := must(s.ChatDecision(ctx, a, sent.Reply, 0, "apply"))(t).Actions[0]
			if first.Result != "CC" || first.State != "failed" {
				t.Fatal(first)
			}
			retry := must(s.ChatDecision(ctx, a, sent.Reply, 0, "apply"))(t).Actions[0]
			if retry.State != "done" || hooks.Load() != 1 || tests.Load() != 2 || len(must(s.Repositories(ctx, a, "CC"))(t)) != 1 {
				t.Fatal(retry)
			}
			if must(s.FindRepositories(ctx, a, provider, "owner/client"))(t)[0].Project != "CC" {
				t.Fatal("no deduplication")
			}
		})
	}
}
