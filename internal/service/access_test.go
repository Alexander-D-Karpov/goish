package service_test

import (
	"strings"
	"testing"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestT02SignIn(t *testing.T) {
	s := testkit.Service(t)
	id := service.Identity{Provider: "github", Subject: "42", Login: "first"}
	u := must(s.SignIn(t.Context(), id))(t)
	if u.IsAdmin || u.CanCreate {
		t.Fatal("the first account must not get rights")
	}
	must(s.GrantAdmin(t.Context(), "github", "42", ""))(t)
	id.Login = "renamed"
	again := must(s.SignIn(t.Context(), id))(t)
	if again.ID != u.ID || !again.IsAdmin {
		t.Fatal("a renamed login must keep the account and its rights")
	}
	other := must(s.SignIn(t.Context(), service.Identity{Provider: "github", Subject: "43", Login: "first"}))(t)
	if other.ID == u.ID || other.Login == u.Login {
		t.Fatal("another subject must become another account with its own login")
	}
}

func TestT03ProjectRights(t *testing.T) {
	s := testkit.Service(t)
	u := must(s.SignIn(t.Context(), service.Identity{Provider: "github", Subject: "1", Login: "plain"}))(t)
	_, err := s.CreateProject(t.Context(), service.As(u, "human"), service.CreateProject{Key: "NOPE", Name: "x"})
	want(t, err, "forbidden")
	a := testkit.User(t, s, "owner")
	p := testkit.Project(t, s, a, "AEGO", false)
	if p.Visibility != "private" || p.Role != "owner" {
		t.Fatalf("%+v", p)
	}
	if st := must(s.Statuses(t.Context(), a, "AEGO"))(t); len(st) != 6 {
		t.Fatalf("%d columns", len(st))
	}
	_, err = s.CreateProject(t.Context(), a, service.CreateProject{Key: "aego", Name: "again"})
	want(t, err, "invalid")
}

func secret(i service.InviteResult) string { _, s, _ := strings.Cut(i.URL, "#"); return s }

func TestT04Invitations(t *testing.T) {
	s := testkit.Service(t)
	owner, guest, stranger := testkit.User(t, s, "owner"), testkit.User(t, s, "guest"), testkit.User(t, s, "stranger")
	testkit.Project(t, s, owner, "AEGO", false)
	inv := must(s.Invite(t.Context(), owner, "AEGO", service.Invite{Login: "guest", Role: "member"}))(t)
	_, err := s.OpenInvitation(t.Context(), stranger, secret(inv), true)
	want(t, err, "not_found")
	must(s.OpenInvitation(t.Context(), guest, secret(inv), true))(t)
	_, err = s.OpenInvitation(t.Context(), guest, secret(inv), true)
	if err == nil {
		t.Fatal("an invitation works once")
	}
	if r := must(s.ProjectView(t.Context(), guest, "AEGO"))(t).Role; r != "member" {
		t.Fatal(r)
	}
	revoked := must(s.Invite(t.Context(), owner, "AEGO", service.Invite{Login: "stranger", Role: "member"}))(t)
	ok(t, s.RevokeInvitation(t.Context(), owner, revoked.ID))
	_, err = s.OpenInvitation(t.Context(), stranger, secret(revoked), true)
	want(t, err, "not_found")
}

func TestT05Matrix(t *testing.T) {
	s := testkit.Service(t)
	people := map[string]*service.Actor{"guest": service.Guest()}
	for _, l := range []string{"owner", "maintainer", "member", "reporter", "outsider"} {
		people[l] = testkit.User(t, s, l)
	}
	for _, key := range []string{"PUB", "PRIV"} {
		testkit.Project(t, s, people["owner"], key, key == "PUB")
		for _, r := range []string{"maintainer", "member", "reporter"} {
			testkit.Member(t, s, people["owner"], key, r, r)
		}
	}
	perms := map[string]service.Perm{"read": service.ReadIssues, "report": service.Report, "comment": service.Comment, "edit": service.EditIssue, "move": service.MoveIssue, "triage": service.Triage, "configure": service.Configure, "administer": service.Administer}
	table := []struct {
		who     string
		public  []string
		private []string
	}{
		{"guest", []string{"read"}, nil},
		{"outsider", []string{"read", "report", "comment"}, nil},
		{"reporter", []string{"read", "report", "comment"}, []string{"read", "report", "comment"}},
		{"member", []string{"read", "report", "comment", "edit", "move"}, []string{"read", "report", "comment", "edit", "move"}},
		{"maintainer", []string{"read", "report", "comment", "edit", "move", "triage", "configure"}, []string{"read", "report", "comment", "edit", "move", "triage", "configure"}},
		{"owner", []string{"read", "report", "comment", "edit", "move", "triage", "configure", "administer"}, []string{"read", "report", "comment", "edit", "move", "triage", "configure", "administer"}},
	}
	for _, row := range table {
		for key, list := range map[string][]string{"PUB": row.public, "PRIV": row.private} {
			for name, p := range perms {
				_, err := s.Allowed(t.Context(), people[row.who], key, p)
				if got := err == nil; got != domain.In(list, name) {
					t.Errorf("%s %s %s: %v", row.who, key, name, err)
				}
			}
		}
	}
	testkit.Project(t, s, testkit.User(t, s, "other"), "TERN", false)
	_, err := s.Project(t.Context(), people["maintainer"], "TERN")
	want(t, err, "not_found")
	want(t, s.AddMember(t.Context(), people["maintainer"], "PRIV", "outsider", "maintainer"), "forbidden")
}

func TestT06TransferAndArchive(t *testing.T) {
	s := testkit.Service(t)
	owner, next, outsider := testkit.User(t, s, "owner"), testkit.User(t, s, "next"), testkit.User(t, s, "outsider")
	testkit.Project(t, s, owner, "AEGO", true)
	testkit.Member(t, s, owner, "AEGO", "next", "maintainer")
	i := testkit.Issue(t, s, owner, "AEGO", service.CreateIssue{})
	ok(t, s.Transfer(t.Context(), owner, "AEGO", "next"))
	ok(t, s.AnswerTransfer(t.Context(), next, "AEGO", true))
	if r := must(s.ProjectView(t.Context(), next, "AEGO"))(t).Role; r != "owner" {
		t.Fatal(r)
	}
	if r := must(s.ProjectView(t.Context(), owner, "AEGO"))(t).Role; r == "owner" {
		t.Fatal("two owners")
	}
	must(s.Issue(t.Context(), outsider, i.Key))(t)
	must(s.SetVisibility(t.Context(), next, "AEGO", service.SetVisibility{Visibility: "private", Confirm: "AEGO"}))(t)
	_, err := s.Issue(t.Context(), outsider, i.Key)
	want(t, err, "not_found")
	must(s.Archive(t.Context(), next, "AEGO", true))(t)
	must(s.Issue(t.Context(), next, i.Key))(t)
	_, err = s.CreateIssue(t.Context(), next, "AEGO", service.CreateIssue{Title: "late"})
	want(t, err, "archived")
	must(s.Archive(t.Context(), next, "AEGO", false))(t)
	testkit.Issue(t, s, next, "AEGO", service.CreateIssue{})
}

func TestT09ForeignReferences(t *testing.T) {
	s := testkit.Service(t)
	owner, dev, other := testkit.User(t, s, "owner"), testkit.User(t, s, "dev"), testkit.User(t, s, "other")
	testkit.Project(t, s, owner, "AEGO", false)
	testkit.Project(t, s, other, "TERN", false)
	testkit.Member(t, s, owner, "AEGO", "dev", "member")
	foreign := must(s.Statuses(t.Context(), other, "TERN"))(t)[0]
	label := must(s.Labels(t.Context(), other, "TERN"))(t)[0]
	for _, in := range []service.CreateIssue{{Title: "x", StatusID: &foreign.ID}, {Title: "x", Labels: append([]uuidT{}, label.ID)}, {Title: "x", Assignee: "other"}} {
		_, err := s.CreateIssue(t.Context(), owner, "AEGO", in)
		want(t, err, "invalid")
	}
	i := testkit.Issue(t, s, owner, "AEGO", service.CreateIssue{Assignee: "dev"})
	ok(t, s.RemoveMember(t.Context(), owner, "AEGO", dev.User.ID))
	d := must(s.Issue(t.Context(), owner, i.Key))(t)
	if d.Assignee != "" {
		t.Fatal("the issue must lose a removed assignee")
	}
	if a := must(s.Activity(t.Context(), owner, i.Key, 0, 10))(t); len(a) < 2 || a[0].Kind != "assignee" {
		t.Fatalf("%+v", a)
	}
}

func TestT31TokenLimits(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	aego := testkit.Project(t, s, a, "AEGO", false)
	testkit.Project(t, s, a, "TERN", true)
	mine, tern := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{Title: "needle one"}), testkit.Issue(t, s, a, "TERN", service.CreateIssue{Title: "needle two"})
	must(s.CreateIdea(t.Context(), a, service.IdeaInput{Title: ptr("needle idea")}))(t)
	tok := testkit.Token(a, "mcp", service.Grant{Projects: []uuidT{aego.ID}, Scopes: []string{service.ScopeProjectsRead, service.ScopeIssuesRead}})
	must(s.Issue(t.Context(), tok, mine.Key))(t)
	_, err := s.Issue(t.Context(), tok, tern.Key)
	want(t, err, "not_found")
	page := must(s.Issues(t.Context(), tok, service.Filter{Search: "needle"}))(t)
	if len(page.Items) != 1 {
		t.Fatalf("%d issues", len(page.Items))
	}
	_, err = s.Ideas(t.Context(), tok, service.IdeaFilter{})
	want(t, err, "forbidden")
	found := must(s.Search(t.Context(), tok, "needle", "", false))(t)
	if len(found.Issues) != 1 || len(found.Ideas) != 0 {
		t.Fatalf("%+v", found)
	}
	_, err = s.UpdateIssue(t.Context(), tok, mine.Key, service.UpdateIssue{Version: mine.Version, Title: ptr("changed")})
	want(t, err, "forbidden")
	_, err = s.CreateToken(t.Context(), tok, service.TokenInput{Name: "x", Kind: "api", Scopes: []string{"issues:read"}})
	want(t, err, "forbidden")
}

func TestFineGrainedTokens(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	testkit.Project(t, s, a, "AEGO", false)
	testkit.Project(t, s, a, "TERN", false)
	i, j := testkit.Issue(t, s, a, "AEGO", service.CreateIssue{}), testkit.Issue(t, s, a, "TERN", service.CreateIssue{})
	v := must(s.CreateToken(t.Context(), a, service.TokenInput{Name: "ci", Kind: "api", Scopes: []string{"issues:read"}, Projects: []string{"AEGO", "TERN"},
		ProjectScopes: map[string][]string{"TERN": {"issues:read", "comments:write"}}, Networks: []string{"10.0.0.0/8"}}))(t)
	_, err := s.TokenActor(t.Context(), v.Secret, "api", "192.0.2.1")
	want(t, err, "forbidden")
	_, err = s.TokenActor(t.Context(), v.Secret, "mcp", "10.1.1.1")
	want(t, err, "unauthorized")
	tok := must(s.TokenActor(t.Context(), v.Secret, "api", "10.1.1.1"))(t)
	_, err = s.AddComment(t.Context(), tok, i.Key, service.AddComment{Body: "hi"})
	want(t, err, "forbidden")
	must(s.AddComment(t.Context(), tok, j.Key, service.AddComment{Body: "hi"}))(t)
	fresh := must(s.RotateToken(t.Context(), a, v.ID))(t)
	_, err = s.TokenActor(t.Context(), v.Secret, "api", "10.1.1.1")
	want(t, err, "unauthorized")
	must(s.TokenActor(t.Context(), fresh.Secret, "api", "10.1.1.1"))(t)
	ok(t, s.RevokeToken(t.Context(), a, v.ID))
	_, err = s.TokenActor(t.Context(), fresh.Secret, "api", "10.1.1.1")
	want(t, err, "unauthorized")
}

func TestT50Identities(t *testing.T) {
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	ok(t, s.LinkIdentity(t.Context(), a, service.Identity{Provider: "oidc", Subject: "abc", Login: "owner"}))
	same := must(s.SignIn(t.Context(), service.Identity{Provider: "oidc", Subject: "abc", Login: "owner"}))(t)
	if same.ID != a.User.ID {
		t.Fatal("a linked identity must open the same account")
	}
	other := must(s.SignIn(t.Context(), service.Identity{Provider: "oidc", Subject: "zzz", Login: "owner", Email: "owner@example.test", EmailVerified: true}))(t)
	if other.ID == a.User.ID {
		t.Fatal("the same email must not merge accounts")
	}
	want(t, s.LinkIdentity(t.Context(), a, service.Identity{Provider: "oidc", Subject: "zzz"}), "identity_taken")
	ok(t, s.UnlinkIdentity(t.Context(), a, "oidc", []string{"github", "oidc"}))
	want(t, s.UnlinkIdentity(t.Context(), a, "github", []string{"github", "oidc"}), "last_identity")
}
