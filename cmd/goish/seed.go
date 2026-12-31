package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"go.akarpov.ru/goish/internal/app"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

type demoIssue struct {
	project, title, body, kind, group, priority, severity, assignee string
	due                                                             int
	hours                                                           [3]float64
	checks                                                          []string
}

var demoProjects = []service.CreateProject{
	{Key: "AEGO", Name: "Aego", Hue: "coral", Visibility: "public", PublicReports: true, PublicComments: true, Description: "Framework for native applications in Go. Report bugs in the editor, the runtime and the exporter here."},
	{Key: "TERN", Name: "Tern", Hue: "teal", Description: "Search engine experiments."},
	{Key: "MEME", Name: "MemeSearch", Hue: "violet", Visibility: "public", PublicReports: true, PublicComments: true, Description: "Search memes by text, picture or meaning."},
	{Key: "CAL", Name: "ACalendar", Hue: "blue", Visibility: "public", PublicReports: true, PublicComments: true, Description: "Calendar and todos on your own server."},
}

var demoIssues = []demoIssue{
	{"AEGO", "Export loses audio tracks on Windows", "The exported video is silent when the project has more than one audio track.\n\n## How to reproduce\n\n1. Add two audio tracks.\n2. Export to mp4 on Windows.", "bug", "testing", "urgent", "blocker", "sanspie", 2, [3]float64{3, 3.5, 4}, nil},
	{"AEGO", "Sprites disappear after the resolution changes in the editor", "Sprites that were already on the scene stop drawing after the preview resolution changes. The scene file still contains them.\n\n## How to reproduce\n\n1. Open a scene with at least two sprites.\n2. Switch the preview from 1080p to 720p.\n\n## What should happen\n\nChanging the resolution keeps every sprite visible.", "bug", "in_progress", "high", "major", "sanspie", 0, [3]float64{2, 3, 5}, []string{"Reproduce on 0.16", "Find where the draw list is rebuilt", "Fix the rebuild after a resize", "Add a regression test", "Check a scene with two cameras"}},
	{"AEGO", "Scene autosave overwrites the file after a failed import", "", "bug", "todo", "high", "critical", "sanspie", -1, [3]float64{3, 4, 6}, nil},
	{"AEGO", "Keep the camera position between sessions", "", "improvement", "todo", "normal", "", "", 0, [3]float64{2, 2, 2}, nil},
	{"AEGO", "Audio import ignores the sample rate", "", "bug", "todo", "normal", "major", "maxim", 9, [3]float64{3, 4, 5}, nil},
	{"AEGO", "Editor start takes 9 seconds on a large project", "", "improvement", "todo", "normal", "", "", 0, [3]float64{4, 6, 8}, []string{"Profile the start", "Load previews later", "Measure again"}},
	{"AEGO", "Move node naming to a per-parent counter", "", "task", "in_progress", "normal", "", "sanspie", 0, [3]float64{2, 2, 2}, nil},
	{"AEGO", "Remove the unused steering helpers", "", "task", "review", "low", "", "maxim", 0, [3]float64{1, 1, 1}, nil},
	{"AEGO", "Drag several layers at once", "", "feature", "backlog", "low", "", "", 0, [3]float64{3, 4, 6}, nil},
	{"AEGO", "Custom keyboard shortcuts", "", "feature", "backlog", "low", "", "", 0, [3]float64{}, nil},
	{"TERN", "Compare compact index layouts on the 1M set", "", "task", "todo", "normal", "", "sanspie", 0, [3]float64{4, 6, 8}, []string{"Write the postings next to the vectors", "Measure the size", "Measure recall", "Write down the result"}},
	{"TERN", "Query encoder holds memory after the first request", "", "bug", "in_progress", "normal", "major", "sanspie", 0, [3]float64{2, 3, 4}, nil},
	{"TERN", "Log slow queries", "", "improvement", "backlog", "low", "", "sanspie", 0, [3]float64{1, 1, 1}, nil},
	{"MEME", "Search ignores text inside GIF frames", "", "bug", "testing", "normal", "minor", "sanspie", 0, [3]float64{2, 2, 2}, nil},
	{"MEME", "Show the source next to each result", "", "feature", "todo", "low", "", "sanspie", 0, [3]float64{1, 1, 1}, nil},
	{"CAL", "Colour picker on the event card", "", "feature", "review", "normal", "", "sanspie", 0, [3]float64{1, 1.5, 2}, []string{"Palette", "Save the colour", "Phone layout", "Dark theme"}},
	{"CAL", "Declined invites stay in the week view", "", "bug", "todo", "normal", "minor", "sanspie", 6, [3]float64{1, 1.5, 2}, nil},
	{"CAL", "Reminder fires twice after a timezone change", "", "bug", "todo", "high", "major", "sanspie", -2, [3]float64{2, 2, 2}, nil},
}

// seed fills an empty database; it refuses to touch real data.
func seed(ctx context.Context, args []string) error {
	a, err := open(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	var people int
	if err := a.Service.Pool().QueryRow(ctx, "select count(*) from users").Scan(&people); err != nil {
		return err
	}
	if people > 0 {
		return errors.New("the database already has people, demo data needs an empty one")
	}
	owner, err := demo(ctx, a)
	if err != nil {
		return err
	}
	if slices.Contains(args, "--big") {
		if err := big(ctx, a); err != nil {
			return err
		}
	}
	token, err := a.Service.CreateToken(ctx, owner, service.TokenInput{Name: "demo", Kind: "api", Scopes: service.AllScopes, AllProjects: true, Days: 7})
	if err != nil {
		return err
	}
	fmt.Println("GOISH_TOKEN=" + token.Secret)
	if a.Config.Dev {
		secret, s, err := a.Service.StartSession(ctx, *owner.User, "Demo browser")
		if err != nil {
			return err
		}
		fmt.Println("GOISH_SESSION=" + secret + "\nGOISH_CSRF=" + s.Csrf)
	}
	return nil
}

func demo(ctx context.Context, a *app.App) (*service.Actor, error) {
	s := a.Service
	people := map[string]*service.Actor{}
	for n, login := range []string{"sanspie", "maxim", "lena-k", "artem-r"} {
		u, err := s.SignIn(ctx, service.Identity{Provider: "github", Subject: fmt.Sprint("demo-", n), Login: login, Name: login})
		if err != nil {
			return nil, err
		}
		if _, err := s.Pool().Exec(ctx, `update users set can_create = true, is_admin = login = 'sanspie', created_at = now() - interval '60 days' where id = $1`, u.ID); err != nil {
			return nil, err
		}
		if u, err = s.Queries().GetUser(ctx, u.ID); err != nil {
			return nil, err
		}
		people[login] = service.As(u, domain.SourceHuman)
		people[login].AuthAt = time.Now()
	}
	owner := people["sanspie"]
	for _, p := range demoProjects {
		p.TimeZone = "Europe/Moscow"
		if _, err := s.CreateProject(ctx, owner, p); err != nil {
			return nil, err
		}
		for login, role := range map[string]string{"maxim": domain.RoleMaintainer.String(), "artem-r": domain.RoleMember.String()} {
			if err := s.AddMember(ctx, owner, p.Key, login, role); err != nil {
				return nil, err
			}
		}
	}
	for _, d := range demoIssues {
		in := service.CreateIssue{Type: d.kind, Title: d.title, Body: d.body, Group: d.group, Assignee: d.assignee, Priority: d.priority, Severity: d.severity, Checklist: d.checks}
		if d.due != 0 || d.group == "in_progress" && d.kind == "bug" {
			in.DueOn = time.Now().AddDate(0, 0, d.due).Format(time.DateOnly)
		}
		if d.hours[1] > 0 {
			in.Estimate = &domain.Estimate{Scope: "delivery", Min: int32(d.hours[0] * 60), Likely: int32(d.hours[1] * 60), Max: int32(d.hours[2] * 60), Confidence: "medium", Reason: "Fix and regression test"}
		}
		if _, err := s.CreateIssue(ctx, owner, d.project, in); err != nil {
			return nil, fmt.Errorf("%s: %w", d.title, err)
		}
	}
	if err := demoAgent(ctx, s, owner); err != nil {
		return nil, err
	}
	return owner, demoTalk(ctx, s, people)
}

func demoTalk(ctx context.Context, s *service.Service, people map[string]*service.Actor) error {
	owner, reporter := people["sanspie"], people["lena-k"]
	for _, l := range []service.LinkInput{{Kind: "blocks", Target: "AEGO-5"}, {Kind: "related", Target: "AEGO-2"}} {
		if _, err := s.AddLink(ctx, owner, "AEGO-1", l); err != nil {
			return err
		}
	}
	for _, c := range []struct {
		who  *service.Actor
		text string
	}{{reporter, "It also happens when I drag the window to the second monitor."}, {owner, "The draw list is rebuilt before the new viewport size is stored. See AEGO-7 for the naming part."}, {people["maxim"], "@sanspie can we ship this in 0.17?"}} {
		if _, err := s.AddComment(ctx, c.who, "AEGO-2", service.AddComment{Body: c.text}); err != nil {
			return err
		}
	}
	for key, text := range map[string]string{"AEGO": "Sprites vanish after a window resize\n\nI resized the editor window and half of my sprites are gone. They come back after a restart I think", "MEME": "All my uploads are gone after the update", "CAL": "Wrong week number in January"} {
		if _, err := s.SubmitReport(ctx, reporter, key, service.SubmitReport{Text: text}); err != nil {
			return err
		}
	}
	for _, t := range []string{"Animation debugger", "Service that compares builds", "Weekly digest in Telegram", "Radio schedule as a calendar feed"} {
		if _, err := s.CreateIdea(ctx, owner, service.IdeaInput{Title: &t}); err != nil {
			return err
		}
	}
	return demoPlan(ctx, s, owner)
}

func demoPlan(ctx context.Context, s *service.Service, owner *service.Actor) error {
	epic, err := s.CreateIssue(ctx, owner, "AEGO", service.CreateIssue{Type: "epic", Title: "Debugging animations", Body: "An animator finds the frame where an event fires wrong without playing the whole scene."})
	if err != nil {
		return err
	}
	story, err := s.CreateIssue(ctx, owner, "AEGO", service.CreateIssue{Type: "story", Title: "Jump to a selected frame to check an event", Parent: epic.Key})
	if err != nil {
		return err
	}
	for _, t := range []string{"Seek the timeline to a frame", "Keep playback events silent while seeking"} {
		if _, err := s.CreateIssue(ctx, owner, "AEGO", service.CreateIssue{Title: t, Parent: story.Key, Estimate: &domain.Estimate{Min: 60, Likely: 120, Max: 180, Confidence: "medium"}}); err != nil {
			return err
		}
	}
	if _, err := s.AddCriterion(ctx, owner, story.Key, "The preview shows the chosen frame at once"); err != nil {
		return err
	}
	name, day := "0.17", time.Now().AddDate(0, 0, 10).Format(time.DateOnly)
	r, err := s.CreateRelease(ctx, owner, "AEGO", service.ReleaseInput{Name: &name, PlannedOn: &day})
	if err != nil {
		return err
	}
	for _, ref := range []string{"AEGO-1", "AEGO-2"} {
		d, err := s.Issue(ctx, owner, ref)
		if err != nil {
			return err
		}
		if _, err := s.UpdateIssue(ctx, owner, ref, service.UpdateIssue{Version: d.Version, Release: domain.Some(r.ID)}); err != nil {
			return err
		}
	}
	return nil
}

const words = `array['editor','timeline','экспорт','импорт','sprite','сцена','index','запрос','calendar','событие','поиск','cache','ошибка','resize','звук','upload','слой','camera','память','таймер']`

// big generates the control set for load tests inside PostgreSQL, the same way every time.
func big(ctx context.Context, a *app.App) error {
	pool := a.Service.Pool()
	for _, sql := range []string{
		`select setseed(0.42)`,
		`insert into users (login, name) select 'load-' || n, 'Load ' || n from generate_series(1, 1000) n`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			return err
		}
	}
	owner, err := a.Service.SignIn(ctx, service.Identity{Provider: "github", Subject: "demo-0", Login: "sanspie"})
	if err != nil {
		return err
	}
	actor := service.As(owner, domain.SourceHuman)
	total := 0
	for n := range 46 {
		visibility := "private"
		if n%3 == 0 {
			visibility = "public"
		}
		key := fmt.Sprintf("LOAD%d", n+1)
		if _, err := a.Service.CreateProject(ctx, actor, service.CreateProject{Key: key, Name: "Load " + fmt.Sprint(n+1), Hue: domain.Hues[n%len(domain.Hues)], Visibility: visibility, TimeZone: "UTC"}); err != nil {
			return err
		}
		count := 1000 + rand.New(rand.NewPCG(42, uint64(n))).IntN(1600)
		if n == 0 {
			count = 20000
		}
		if err := bigProject(ctx, a, key, count); err != nil {
			return err
		}
		total += count
	}
	if _, err := pool.Exec(ctx, `insert into comments (issue_id, author_id, body, created_at)
		select i.id, i.author_id, 'Комментарий про ' || (`+words+`)[1 + (i.number + g) % 20] || ' and ' || (`+words+`)[1 + (i.number * 7 + g) % 20], i.created_at + g * interval '1 hour'
		from issues i cross join generate_series(1, 5) g where i.title like 'Load %'`); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `insert into ideas (owner_id, title) select $1, 'Idea ' || n || ' ' || (`+words+`)[1 + n % 20] from generate_series(1, 10000) n`, owner.ID); err != nil {
		return err
	}
	_, err = pool.Exec(ctx, "vacuum analyze")
	fmt.Println("generated", total, "issues")
	return err
}

func bigProject(ctx context.Context, a *app.App, key string, count int) error {
	_, err := a.Service.Pool().Exec(ctx, `with p as (select id, owner_id from projects where key = $1),
		s as (select array_agg(id order by position) as ids from project_statuses where project_id = (select id from p)),
		u as (select array_agg(id order by login) as ids from users where login like 'load-%')
		insert into issues (project_id, number, title, body, type, status_id, author_id, assignee_id, priority, intake, due_on, rank, created_at, updated_at, last_activity_at, closed_at, resolution)
		select p.id, g.n, 'Load ' || (`+words+`)[1 + g.n % 20] || ' ' || (`+words+`)[1 + (g.n * 7) % 20] || ' ' || g.n, repeat((`+words+`)[1 + (g.n * 3) % 20] || ' ', 40),
			(array['task', 'bug', 'feature', 'improvement'])[1 + g.n % 4], s.ids[st.pos], p.owner_id,
			case when g.n % 40 = 0 then p.owner_id when g.n % 3 = 0 then u.ids[1 + g.n % 1000] end,
			(array['none', 'low', 'normal', 'high', 'urgent'])[1 + g.n % 5], 'accepted', case when g.n % 6 = 0 then current_date + (g.n % 60) - 20 end,
			g.n::bigint * 65536, at.t, at.t, at.t, case when st.pos = 6 then at.t + interval '3 days' end, case when st.pos = 6 then 'completed' end
		from p, s, u, generate_series(1, $2::int) as g(n)
			cross join lateral (select case when $2 = 20000 and g.n <= 5000 then 2 else 1 + (g.n * 13) % 6 end as pos) st
			cross join lateral (select now() - ((g.n % 500) || ' days')::interval as t) at`, key, count)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	_, err = a.Service.Pool().Exec(ctx, `update projects set next_number = $2 where key = $1`, key, count+1)
	return err
}
