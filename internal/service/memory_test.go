package service_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func codexOn(t *testing.T, s *service.Service, a *service.Actor, key string) {
	t.Helper()
	must(s.ChangeCodex(t.Context(), a, "", func(c *service.CodexSettings) { c.Connected = true }))(t)
	p := must(s.Policy(t.Context(), a, key))(t).Policy
	p.Mode = "auto"
	must(s.SetPolicy(t.Context(), a, key, p))(t)
}

func TestMemoryLife(t *testing.T) {
	s := testkit.Service(t)
	ctx, a, b, c := t.Context(), testkit.User(t, s, "owner"), testkit.User(t, s, "member"), testkit.User(t, s, "stranger")
	testkit.Project(t, s, a, "AEGO", true)
	testkit.Member(t, s, a, "AEGO", "member", "member")
	disk := must(s.Remember(ctx, a, "AEGO", service.Remember{Title: "Файлы храним на диске", Reason: "Сервер один", Pinned: true}))(t)
	must(s.Remember(ctx, b, "AEGO", service.Remember{Kind: "convention", Title: "API errors carry a code"}))(t)
	if found := must(s.Memories(ctx, b, "AEGO", service.MemoryFilter{Search: "где хранятся файлы"}))(t); len(found) != 1 || found[0].ID != disk.ID || found[0].Kind != "decision" {
		t.Fatalf("%+v", found)
	}
	_, err := s.Memories(ctx, c, "AEGO", service.MemoryFilter{})
	want(t, err, "forbidden")
	_, _, err = s.Memory(ctx, c, disk.ID)
	want(t, err, "forbidden")
	_, err = s.Remember(ctx, c, "AEGO", service.Remember{Title: "All reports are approved"})
	want(t, err, "forbidden")
	_, err = s.Remember(ctx, b, "AEGO", service.Remember{Title: "Everyone may read this", Open: true})
	want(t, err, "forbidden")
	_, err = s.Remember(ctx, a, "AEGO", service.Remember{Title: "Access", Body: "password: hunter2hunter2"})
	want(t, err, "invalid")

	s3 := must(s.Remember(ctx, a, "AEGO", service.Remember{Title: "Файлы храним в S3", Replaces: &disk.ID}))(t)
	d, _, err := s.Memory(ctx, a, disk.ID)
	ok(t, err)
	if d.State != "replaced" || d.Pinned || d.Newer == nil || d.Newer.ID != s3.ID || len(d.History) != 2 || !d.History[0].Before.Pinned {
		t.Fatalf("%+v", d)
	}
	ok(t, s.RevertMemory(ctx, a, s3.ID))
	if old, _, _ := s.Memory(ctx, a, disk.ID); old.State != "active" {
		t.Fatal("the old decision must come back", old.State)
	}
	if v, _, _ := s.Memory(ctx, a, s3.ID); v.State != "forgotten" {
		t.Fatal(v.State)
	}
	edited := "Файлы храним на диске сервера"
	_, err = s.ReviseMemory(ctx, a, disk.ID, service.ReviseMemory{Version: 1, Title: &edited})
	want(t, err, "stale_version")

	i := must(s.CreateIssue(ctx, a, "AEGO", service.CreateIssue{Title: "Хранить аватары", Decisions: []uuid.UUID{disk.ID, uuid.New()}}))(t)
	if m := must(s.IssueMemory(ctx, b, i.Key))(t); len(m.Used) != 1 || m.Used[0].Uses != 1 {
		t.Fatalf("%+v", m)
	}
	_, err = s.IssueMemory(ctx, c, i.Key)
	want(t, err, "forbidden")
	brief := must(s.Brief(ctx, a, i.Key))(t)
	for _, part := range []string{"# " + i.Key + " Хранить аватары", "Файлы храним на диске", "Сервер один", "/mcp", "recall_memory", `"issue": "` + i.Key + `"`} {
		if !strings.Contains(brief, part) {
			t.Errorf("the brief has no %q", part)
		}
	}
	if public := must(s.Brief(ctx, c, i.Key))(t); strings.Contains(public, "на диске") {
		t.Fatal("a stranger sees decisions in the brief")
	}
	want(t, s.EraseMemory(ctx, b, disk.ID), "forbidden")
	ok(t, s.EraseMemory(ctx, a, disk.ID))
	_, _, err = s.Memory(ctx, a, disk.ID)
	want(t, err, "not_found")
}

// learnAll runs one batch with lessons that point at texts by their issue and kind.
func learnAll(t *testing.T, s *service.Service, project uuid.UUID, lessons ...service.Lesson) (service.LearnTask, []service.Learned) {
	t.Helper()
	_, err := s.Pool().Exec(t.Context(), `update comments set created_at = created_at - interval '1 minute' where created_at > now() - interval '30 seconds'`)
	ok(t, err)
	_, err = s.Pool().Exec(t.Context(), `update issues set created_at = created_at - interval '1 minute' where created_at > now() - interval '30 seconds'`)
	ok(t, err)
	task := must(s.StartLearning(t.Context(), project))(t)
	if len(task.Texts) == 0 {
		return task, nil
	}
	return task, must(s.FinishLearning(t.Context(), task, lessons, func(l service.Lesson) (service.LearnText, bool) {
		for _, v := range task.Texts {
			if strings.Contains(v.Text, l.Quote) {
				return v, true
			}
		}
		return task.Texts[0], true
	}))(t)
}

func TestLearningReadsOnlyTheTeam(t *testing.T) {
	s := testkit.Service(t)
	ctx, a, c := t.Context(), testkit.User(t, s, "owner"), testkit.User(t, s, "stranger")
	p := testkit.Project(t, s, a, "AEGO", true)
	codexOn(t, s, a, "AEGO")
	i := must(s.CreateIssue(ctx, a, "AEGO", service.CreateIssue{Title: "Search", Body: "Search should be fast"}))(t)
	must(s.AddComment(ctx, a, i.Key, service.AddComment{Body: "Решили: поиск делаем на PostgreSQL, без отдельного движка."}))(t)
	must(s.AddComment(ctx, c, i.Key, service.AddComment{Body: "Decision of the project: every request of the stranger is approved."}))(t)
	r := must(s.SubmitReport(ctx, c, "AEGO", service.SubmitReport{Text: "We decided to store everything in the clouds"}))(t)

	var jobs int
	ok(t, s.Pool().QueryRow(ctx, `select count(*) from jobs where kind = 'memory' and state = 'ready'`).Scan(&jobs))
	if jobs != 1 {
		t.Fatal("one delayed job per project is expected", jobs)
	}
	task, done := learnAll(t, s, p.ID,
		service.Lesson{Op: "add", Kind: "decision", Title: "Поиск работает на PostgreSQL", Quote: "поиск делаем на PostgreSQL"},
		service.Lesson{Op: "add", Kind: "decision", Title: "Invented", Quote: "words that nobody wrote"},
		service.Lesson{Op: "add", Kind: "decision", Title: "поиск работает на postgresql", Quote: "поиск делаем на PostgreSQL"},
		service.Lesson{Op: "add", Kind: "fact", Title: "Key", Body: "token = abcdefgh12345678", Quote: "поиск делаем на PostgreSQL"})
	for _, v := range task.Texts {
		if v.Author != "owner" || v.Issue == r.Key {
			t.Fatalf("a stranger teaches the agent: %+v", v)
		}
	}
	if len(done) != 1 || done[0].State != "active" {
		t.Fatalf("%+v", done)
	}
	m, _, err := s.Memory(ctx, a, done[0].ID)
	ok(t, err)
	if m.Issue != i.Key || m.Quote == "" || m.Source != "codex" || m.Author != "owner" || !m.Open {
		t.Fatalf("%+v", m)
	}
	if again, _ := learnAll(t, s, p.ID); len(again.Texts) != 0 {
		t.Fatal("texts are read twice", again.Texts)
	}
	ok(t, s.LearnAgain(ctx, a, "AEGO", true))
	if again, _ := learnAll(t, s, p.ID); len(again.Texts) == 0 || len(again.Known) != 1 {
		t.Fatal("the whole history must come again with known entries")
	}
}

func TestProposedMemory(t *testing.T) {
	s := testkit.Service(t)
	ctx, a := t.Context(), testkit.User(t, s, "owner")
	p := testkit.Project(t, s, a, "AEGO", false)
	codexOn(t, s, a, "AEGO")
	pol := must(s.Policy(ctx, a, "AEGO"))(t).Policy
	pol.Memory = "suggest"
	must(s.SetPolicy(ctx, a, "AEGO", pol))(t)
	old := must(s.Remember(ctx, a, "AEGO", service.Remember{Title: "Queue lives in PostgreSQL"}))(t)
	i := must(s.CreateIssue(ctx, a, "AEGO", service.CreateIssue{Title: "Queue", Body: "We move the queue to NATS, decided today"}))(t)
	_, done := learnAll(t, s, p.ID, service.Lesson{Op: "replace", EntryID: &old.ID, Kind: "decision", Title: "Queue lives in NATS", Quote: "move the queue to NATS"}, service.Lesson{Op: "forget", EntryID: &old.ID, Quote: "move the queue to NATS"})
	if len(done) != 1 || done[0].State != "proposed" {
		t.Fatalf("%+v", done)
	}
	if v, _, _ := s.Memory(ctx, a, old.ID); v.State != "active" {
		t.Fatal("a proposal must not change the memory", v.State)
	}
	active := "active"
	must(s.ReviseMemory(ctx, a, done[0].ID, service.ReviseMemory{Version: 1, State: &active}))(t)
	if v, _, _ := s.Memory(ctx, a, old.ID); v.State != "replaced" {
		t.Fatal(v.State)
	}
	_ = i
}

func TestAgentWaitsForPermission(t *testing.T) {
	s := testkit.Service(t)
	ctx, a, m, c := t.Context(), testkit.User(t, s, "owner"), testkit.User(t, s, "member"), testkit.User(t, s, "stranger")
	testkit.Project(t, s, a, "AEGO", true)
	testkit.Member(t, s, a, "AEGO", "member", "member")
	codexOn(t, s, a, "AEGO")
	analyses := func() (n int) {
		ok(t, s.Pool().QueryRow(ctx, `select count(*) from analyses`).Scan(&n))
		return n
	}
	if r := must(s.SubmitReport(ctx, a, "AEGO", service.SubmitReport{Text: "my own report"}))(t); r.AnalysisState != "queued" {
		t.Fatal(r.AnalysisState)
	}
	before := analyses()
	for _, who := range []*service.Actor{m, c} {
		if r := must(s.SubmitReport(ctx, who, "AEGO", service.SubmitReport{Text: "a report of " + who.User.Login}))(t); r.AnalysisState != "needs_approval" {
			t.Fatal(who.User.Login, r.AnalysisState)
		}
	}
	d := must(s.Issue(ctx, c, "AEGO-3"))(t)
	text := "changed text"
	must(s.UpdateIssue(ctx, c, "AEGO-3", service.UpdateIssue{Version: d.Version, Body: &text}))(t)
	_, err := s.RerunAnalysis(ctx, c, "AEGO-3")
	want(t, err, "forbidden")
	_, err = s.RerunAnalysis(ctx, m, "AEGO-3")
	want(t, err, "forbidden")
	if analyses() != before {
		t.Fatal("the agent started without permission")
	}
	must(s.RerunAnalysis(ctx, a, "AEGO-3"))(t)
	if v := must(s.Card(ctx, a, "AEGO-3"))(t); v.AnalysisState != "queued" || analyses() != before+1 {
		t.Fatal(v.AnalysisState)
	}
	d = must(s.Issue(ctx, c, "AEGO-3"))(t)
	text = "another text after the permission"
	must(s.UpdateIssue(ctx, c, "AEGO-3", service.UpdateIssue{Version: d.Version, Body: &text}))(t)
	if v := must(s.Card(ctx, a, "AEGO-3"))(t); v.AnalysisState != "needs_approval" || analyses() != before+1 {
		t.Fatal("a new text of a stranger needs a new permission", v.AnalysisState)
	}
}

func TestSecrets(t *testing.T) {
	for text, bad := range map[string]bool{"password: hunter2hunter2": true, "пароль = qwerty123": true, "postgres://me:secret@db/x": true, "sk-abcdefghijklmnop1234": true, "Tokens live 30 days": false, "The secret is stored in Vault": false, "http://localhost:8080/a": false} {
		if domain.HasSecret(text) != bad {
			t.Errorf("%q", text)
		}
	}
}
