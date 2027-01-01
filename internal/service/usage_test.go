package service_test

import (
	"testing"
	"time"

	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestCodexUsage(t *testing.T) {
	ctx := t.Context()
	s := testkit.Service(t)
	a := testkit.User(t, s, "owner")
	if _, err := s.CodexUsage(ctx, a, "", "", ""); err == nil {
		t.Fatal("non-admin saw account usage")
	}
	must(s.GrantAdmin(ctx, "github", "id-owner", ""))(t)
	a.User.IsAdmin = true
	now := time.Date(2027, 1, 2, 1, 0, 0, 0, time.FixedZone("MSK", 3*3600))
	s.SetClock(func() time.Time { return now })
	_, err := s.Pool().Exec(ctx, `insert into agent_runs(kind,state,started_at,tokens_in,tokens_out) values
	('plan','done','2026-12-25 23:59:59Z',1000,1000),
	('analysis','failed','2026-12-26 00:00:00Z',10,1),
	('chat','done','2026-12-31 23:59:59Z',100,8),
	('chat','done','2027-01-01 00:00:00Z',50,5),
	('memory','running','2027-01-01 18:00:00Z',0,0),
	('chat','done','2027-01-02 00:00:00Z',200,30)`)
	ok(t, err)
	get := func(period, from, to string) service.Usage {
		t.Helper()
		u, err := s.CodexUsage(ctx, a, period, from, to)
		ok(t, err)
		return u
	}
	if u := get("", "", ""); u.From != "2027-01-01" || u.To != u.From || u.Days != 1 || u.Runs != 2 || u.Running != 1 || u.Done != 1 || u.Tokens != 55 {
		t.Fatalf("today %+v", u)
	}
	if u := get("yesterday", "", ""); u.Runs != 1 || u.Tokens != 108 {
		t.Fatalf("yesterday %+v", u)
	}
	if u := get("7d", "", ""); u.Runs != 4 || u.Input != 160 || u.Output != 14 || u.Failed != 1 || u.Days != 7 || len(u.Kinds) != 3 || u.Kinds[0].Tokens() != 163 {
		t.Fatalf("week %+v", u)
	}
	if u := get("7d", "", ""); len(u.ByDay) != 3 || u.ByDay[0].Day != "2026-12-26" || u.ByDay[0].Failed != 1 || u.ByDay[2].Runs != 2 || u.PeakTokens != 108 || u.PeakRuns != 2 {
		t.Fatalf("daily breakdown %+v", u)
	}
	if u := get("30d", "", ""); u.Runs != 5 || u.Days != 30 || u.Budget != 30*6_000_000 {
		t.Fatalf("month %+v", u)
	}
	if u := get("custom", "2026-12-26", "2026-12-31"); u.Runs != 2 || u.Tokens != 119 || u.Days != 6 {
		t.Fatalf("custom %+v", u)
	}
	if u := get("custom", "2026-12-01", "2026-12-01"); u.Runs != 0 || u.Tokens != 0 || u.Days != 1 || len(u.Kinds) != 0 {
		t.Fatalf("empty %+v", u)
	}
	for _, pair := range [][2]string{{"2027-01-01", "2027-01-02"}, {"2027-01-01", "2026-12-01"}, {"invalid", "2026-12-01"}, {"", ""}} {
		if _, err := s.CodexUsage(ctx, a, "custom", pair[0], pair[1]); err == nil {
			t.Errorf("accepted invalid dates %v", pair)
		}
	}
	for _, limit := range []int64{4_000_000, 5_000_000, 7_000_000} {
		if limit == 7_000_000 {
			now = now.AddDate(0, 0, 2)
		}
		_, err = s.ChangeCodex(ctx, a, "", func(c *service.CodexSettings) { c.DailyTokens = limit })
		ok(t, err)
	}
	if u := get("7d", "", ""); u.Budget != 4*6_000_000+2*5_000_000+7_000_000 {
		t.Fatalf("historical budget %+v", u)
	}
	if u := get("yesterday", "", ""); u.Budget != 5_000_000 {
		t.Fatalf("previous budget %+v", u)
	}
}
