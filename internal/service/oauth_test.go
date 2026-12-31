package service_test

import (
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestOAuth(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	cli := service.System()
	_, err := s.AddOAuthClient(t.Context(), a, "x", []string{"https://a.test/cb"})
	want(t, err, "not_found")
	_, err = s.AddOAuthClient(t.Context(), cli, "x", []string{"http://evil.test/cb"})
	want(t, err, "invalid")
	c := must(s.AddOAuthClient(t.Context(), cli, "Agent", []string{"http://127.0.0.1/callback", "https://a.test/cb"}))(t)
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	q := func(change ...string) url.Values {
		v := url.Values{"client_id": {c.ID}, "redirect_uri": {"http://127.0.0.1:4567/callback"}, "response_type": {"code"}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "scope": {"projects:read issues:read"}, "resource": {"https://issues.test/mcp"}}
		for i := 0; i < len(change); i += 2 {
			v.Set(change[i], change[i+1])
		}
		return v
	}
	for _, bad := range [][]string{{"client_id", "nope"}, {"redirect_uri", "https://a.test/other"}, {"redirect_uri", "http://127.0.0.1:1/else"}, {"redirect_uri", "http://a.test:80/cb"}} {
		if _, back, err := s.CheckAuthorize(t.Context(), q(bad...)); err == nil || back {
			t.Errorf("%v must not redirect", bad)
		}
	}
	for _, bad := range [][]string{{"response_type", "token"}, {"code_challenge_method", "plain"}, {"resource", "https://other.test"}, {"scope", "admin"}} {
		if _, back, err := s.CheckAuthorize(t.Context(), q(bad...)); err == nil || !back {
			t.Errorf("%v must be refused with a redirect", bad)
		}
	}
	in, _, err := s.CheckAuthorize(t.Context(), q())
	ok(t, err)
	code := must(s.Approve(t.Context(), a, in, service.Consent{Projects: []string{"AEGO"}, Scopes: []string{"issues:read", "issues:write"}, Days: 7}))(t)
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {c.ID}, "redirect_uri": {in.Redirect}, "code_verifier": {"wrong"}}
	if _, err := s.Exchange(t.Context(), form); err == nil {
		t.Fatal("a wrong verifier passed")
	}
	form.Set("code_verifier", verifier)
	one := must(s.Exchange(t.Context(), form))(t)
	if one.Scope != "issues:read" {
		t.Fatal("consent must not add permissions", one.Scope)
	}
	agent := must(s.AgentActor(t.Context(), one.Access, ""))(t)
	must(s.Issues(t.Context(), agent, service.Filter{}))(t)
	_, err = s.TokenActor(t.Context(), one.Access, "api", "")
	want(t, err, "unauthorized")
	two := must(s.Exchange(t.Context(), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {one.Refresh}, "client_id": {c.ID}}))(t)
	_, err = s.AgentActor(t.Context(), one.Access, "")
	want(t, err, "unauthorized")
	must(s.AgentActor(t.Context(), two.Access, ""))(t)
	if _, err := s.Exchange(t.Context(), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {one.Refresh}, "client_id": {c.ID}}); err == nil {
		t.Fatal("a refresh token works once")
	}
	_, err = s.AgentActor(t.Context(), two.Access, "")
	want(t, err, "unauthorized")
}
