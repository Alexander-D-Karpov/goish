package main

import (
	"context"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/service"
)

const demoWish = "In AEGO the timeline should remember its zoom for every scene. And a new rule: the editor never writes into the scene file without an explicit save."

type demoStep struct {
	tool, target, note string
	found              int
}

// demoAgent shows what the memory and the work of the agent look like without a real Codex.
func demoAgent(ctx context.Context, s *service.Service, owner *service.Actor) error {
	p, err := s.Policy(ctx, owner, "AEGO")
	if err != nil {
		return err
	}
	p.Policy.Mode, p.Rules = "auto", "Name the part of the editor first. Every change of the file format needs a migration."
	if _, err := s.SetPolicy(ctx, owner, "AEGO", p.Policy); err != nil {
		return err
	}
	ids := []uuid.UUID{}
	for n, m := range []service.Remember{
		{Title: "Scenes are saved as JSON files", Reason: "Easy to read in a diff"},
		{Title: "Scenes are saved in a binary format with a version in the header", Body: "The JSON export stays as a separate command.", Reason: "Large scenes took 40 seconds to open.", Issue: "AEGO-3"},
		{Title: "The renderer draws in one thread", Body: "Work from other threads goes through the draw queue.", Issue: "AEGO-2", Pinned: true, Open: true},
		{Title: "No cgo in the editor", Kind: "constraint", Reason: "Builds for three systems from one machine."},
		{Title: "The editor must open a scene of 5000 sprites on 4 GB of memory", Kind: "constraint"},
		{Title: "Errors are wrapped with the name of the operation", Kind: "convention", Open: true},
		{Title: "Every fix of a crash comes with a scene in testdata", Kind: "convention"},
		{Title: "Most users run the editor on Windows", Kind: "fact"},
	} {
		if n == 1 {
			m.Replaces = &ids[0]
		}
		v, err := s.Remember(ctx, owner, "AEGO", m)
		if err != nil {
			return err
		}
		ids = append(ids, v.ID)
	}
	if _, err := s.Pool().Exec(ctx, `update memories set decided_at = now() - (n * 11 || ' days')::interval from (select id, row_number() over (order by created_at desc) - 1 as n from memories) o where o.id = memories.id`); err != nil {
		return err
	}
	if _, err := s.Pool().Exec(ctx, `insert into memories (project_id, kind, state, title, quote, issue_id, author_id, source) select project_id, 'decision', 'proposed', 'Undo history is limited to 200 steps', 'let us keep 200 steps, nobody goes further', id, author_id, 'codex' from issues where number = 4 and project_id = (select id from projects where key = 'AEGO')`); err != nil {
		return err
	}
	if _, err := s.Pool().Exec(ctx, `insert into memory_uses (memory_id, issue_id) select m.id, i.id from memories m join issues i on i.project_id = m.project_id where i.number in (1, 2) and m.title in ('The renderer draws in one thread', 'No cgo in the editor')`); err != nil {
		return err
	}
	issue, err := s.Card(ctx, owner, "AEGO-2")
	if err != nil {
		return err
	}
	x, err := s.Project(ctx, owner, "AEGO")
	if err != nil {
		return err
	}
	if err := demoRun(ctx, s, db.AddRunParams{Kind: "analysis", ProjectID: &x.Project.ID, IssueID: &issue.ID, Title: issue.Title, Model: service.DefaultModel}, uuid.Nil, true, demoStep{"think", "", "Looking for the place where the viewport size is stored", 0}, demoStep{"recall", "renderer resize viewport", "", 3}, demoStep{"search_code", "OnResize|viewport", "", 14}, demoStep{"find_issues", "sprites vanish resize", "", 2},
		demoStep{"think", "", "The draw list looks suspicious, reading it", 0}, demoStep{"read_file", "internal/render/batch.go:120-210", "", 91}, demoStep{"commits", "internal/render", "", 20}, demoStep{"read_issue", "AEGO-7", "", 1}, demoStep{"think", "", "", 0}); err != nil {
		return err
	}
	if err := demoRun(ctx, s, db.AddRunParams{Kind: "memory", ProjectID: &x.Project.ID, Title: "Aego", Model: service.DefaultModel}, uuid.Nil, true, demoStep{"think", "", "", 0}); err != nil {
		return err
	}
	return demoChat(ctx, s, owner)
}

func demoRun(ctx context.Context, s *service.Service, arg db.AddRunParams, thread uuid.UUID, end bool, steps ...demoStep) error {
	r, err := s.BeginRun(ctx, arg, thread)
	if err != nil {
		return err
	}
	for _, v := range steps {
		t, err := r.Step(ctx, v.tool, v.target, false)
		if err != nil {
			return err
		}
		if err := t.End(ctx, v.note, v.found, true); err != nil {
			return err
		}
	}
	if err := r.Spend(ctx, 18400, 1250); err != nil || !end {
		return err
	}
	r.Items, r.Saved = 14, 2
	if err := r.End(ctx, ""); err != nil {
		return err
	}
	_, err = s.Pool().Exec(ctx, `update agent_runs set started_at = finished_at - interval '38 seconds' where id = $1`, r.ID)
	return err
}

func demoChat(ctx context.Context, s *service.Service, owner *service.Actor) error {
	sent, err := s.Say(ctx, owner, service.ChatInput{Text: demoWish})
	if err != nil {
		return err
	}
	if err := demoRun(ctx, s, db.AddRunParams{Kind: "chat", UserID: owner.ID(), Subject: &sent.Reply, Title: "Timeline zoom", Model: service.DefaultModel}, sent.Thread, true, demoStep{"think", "", "Checking what is decided about the scene file", 0}, demoStep{"recall", "scene file format save", "", 2}, demoStep{"find_issues", "timeline zoom", "", 1}, demoStep{"think", "", "", 0}); err != nil {
		return err
	}
	task, err := s.StartChat(ctx, sent.Reply)
	if err != nil {
		return err
	}
	memory, err := s.Memories(ctx, owner, "AEGO", service.MemoryFilter{Search: "binary format"})
	if err != nil {
		return err
	}
	return s.FinishChat(ctx, task, service.ChatReply{Reply: "I made one issue. The zoom goes into the settings of the editor, not into the scene file, because of your new rule. I also wrote the rule down.",
		Actions: []service.ChatAction{{Kind: "create_issue", Project: "AEGO", Type: "improvement", Title: "Remember the zoom of the timeline for every scene", Priority: "normal", Group: "backlog", Decisions: []string{memory[0].ID.String()},
			Body: "## Why\n\nPeople set the zoom again every time they open a scene.\n\n## What to do\n\nKeep the zoom per scene in the settings of the editor and restore it when the scene opens.\n\n## Keep in mind\n\nThe scene file does not change without an explicit save, so the zoom must not go there.\n\n## Done when\n\n- a scene opens with the zoom it had last time\n- opening a scene does not mark it as changed"}},
		Memory: []service.Lesson{{Op: "add", Project: "AEGO", Kind: "constraint", Title: "The editor never writes into the scene file without an explicit save", Quote: "the editor never writes into the scene file without an explicit save"}}}, 0, 0)
}
