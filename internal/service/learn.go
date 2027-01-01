package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

const (
	learnDelay = 90 * time.Second
	learnTexts = 30
	learnBytes = 60 << 10
)

// learnFrom lists the changes that may carry a decision of the team.
var learnFrom = []string{"comment", "reply", "comment_edited", "created", "edited", "status", "accepted", "rejected", "criterion", "epic"}

// Lesson is one change of the memory that Codex offers; the quote ties it to words a person really wrote.
type Lesson struct {
	Op      string `json:"op"`
	Project string `json:"project"`
	Entry   string `json:"entry"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	Reason  string `json:"reason"`
	Source  string `json:"source"`
	Quote   string `json:"quote"`

	EntryID *uuid.UUID `json:"-"`
}

// Learned is what really changed.
type Learned struct {
	ID    uuid.UUID `json:"id"`
	Op    string    `json:"op"`
	Title string    `json:"title"`
	Kind  string    `json:"kind"`
	State string    `json:"state"`
}

type LearnText struct {
	Kind      string
	Ref       string
	At        time.Time
	AuthorID  uuid.UUID
	Author    string
	Role      string
	Issue     string
	IssueID   uuid.UUID
	CommentID *uuid.UUID
	Title     string
	Text      string
	Open      bool
}

func plain(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// learn applies one lesson; a quote that is not in the text, a repeat or a secret is dropped without an error.
func (tx *Tx) learn(ctx context.Context, project uuid.UUID, mode string, l Lesson, from LearnText) (*Learned, error) {
	quote := strings.TrimSpace(l.Quote)
	if len([]rune(quote)) < 6 || !strings.Contains(plain(from.Text), plain(quote)) || (l.Op != "add" && l.EntryID == nil) {
		return nil, nil
	}
	if l.Op == "forget" {
		old, err := tx.LockMemory(ctx, *l.EntryID)
		if err != nil || old.ProjectID != project || old.State != memoryActive || mode != "auto" {
			return nil, ignoreMissing(err)
		}
		f := fieldsOf(old)
		f.State, f.Pinned = memoryForgotten, false
		return &Learned{old.ID, l.Op, old.Title, old.Kind, f.State}, tx.saveMemory(ctx, old, memoryForgotten, f)
	}
	if _, err := tx.MemoryTitle(ctx, project, strings.TrimSpace(l.Title)); err == nil || !missing(err) {
		return nil, err
	}
	state := memoryActive
	if mode != "auto" {
		state = memoryProposed
	}
	arg := db.AddMemoryParams{ProjectID: project, Kind: l.Kind, State: state, Title: l.Title, Body: l.Body, Reason: l.Reason, Open: from.Open, Source: domain.SourceCodex, Quote: domain.Shorten(quote, 600), CommentID: from.CommentID, AuthorID: &from.AuthorID, DecidedAt: from.At}
	if from.IssueID != uuid.Nil {
		arg.IssueID = &from.IssueID
	}
	if l.Op == "replace" {
		arg.Replaces = l.EntryID
	}
	id, err := tx.keep(ctx, arg)
	var bad *domain.Error
	if errors.As(err, &bad) && bad.Status < 500 {
		return nil, nil
	}
	return &Learned{id, l.Op, l.Title, arg.Kind, state}, err
}

func ignoreMissing(err error) error {
	if missing(err) {
		return nil
	}
	return err
}

// LearnTask is a batch of team texts written after the last one that the agent has read.
type LearnTask struct {
	Project  db.Project
	Policy   db.AnalysisPolicy
	Settings CodexSettings
	Texts    []LearnText
	Known    []Memory
	Wait     time.Duration
	More     bool
}

const learnQuery = `with team as (select owner_id as id, 'owner' as role from projects where id = $1 union all select user_id, role from members where project_id = $1 and role in ('member', 'maintainer')),
	own as (select i.*, p.key from issues i join projects p on p.id = i.project_id where i.project_id = $1 and i.hidden_at is null),
	texts as (
		select 'comment' as kind, 'c' || c.id as ref, c.created_at as at, c.author_id, c.body as text, i.id as issue_id, c.id as comment_id from comments c join own i on i.id = c.issue_id where c.hidden_at is null and c.client <> 'Codex'
		union all select 'issue', 'i' || i.id, i.created_at, i.author_id, coalesce(nullif(i.source_text, ''), i.body), i.id, null from own i
		union all select 'edit', 'e' || r.id, r.created_at, r.editor_id, i.body, i.id, null from text_revisions r join own i on i.id = r.issue_id
		union all select 'result', 'r' || i.id, i.closed_at, coalesce((select a.actor_id from activity a where a.issue_id = i.id and a.kind = 'status' order by a.id desc limit 1), i.author_id), i.resolution_note, i.id, null from own i where i.closed_at is not null)
	select t.kind, t.ref, t.at, t.author_id, u.login as author, team.role, i.key || '-' || i.number as issue, t.issue_id, t.comment_id, i.title, left(t.text, 6000) as text, i.intake = 'accepted' and $4 as open
	from texts t join team on team.id = t.author_id join users u on u.id = t.author_id join own i on i.id = t.issue_id
	where (t.at, t.ref) > ($2, $3) and t.at < now() - interval '5 seconds' and (length(t.text) > 20 or t.kind = 'issue') order by t.at, t.ref limit $5`

// StartLearning reads only texts of the team: words of strangers never become a decision.
func (s *Service) StartLearning(ctx context.Context, project uuid.UUID) (LearnTask, error) {
	var t LearnTask
	var err error
	if t.Project, err = s.q.GetProject(ctx, project); err != nil {
		return t, translate(err)
	}
	if t.Policy, err = s.q.GetPolicy(ctx, project); err != nil {
		return t, translate(err)
	}
	if t.Settings, err = s.CodexSettings(ctx); err != nil {
		return t, err
	}
	if t.Policy.Mode == "off" || t.Policy.Memory == "off" || t.Project.ArchivedAt != nil {
		return t, nil
	}
	if !t.Settings.Connected || t.Settings.Paused {
		t.Wait = 30 * time.Minute
		return t, nil
	}
	if t.Wait, err = s.untilLimit(ctx, t.Policy, t.Settings, &t.Project.OwnerID); err != nil || t.Wait > 0 {
		return t, err
	}
	mark, err := s.q.MemoryMark(ctx, project)
	if missing(err) {
		mark.ReadAt, err = s.now().AddDate(0, 0, -30), nil
	}
	if err != nil {
		return t, translate(err)
	}
	if t.Texts, err = many[LearnText](ctx, s.pool, learnQuery, project, mark.ReadAt, mark.ReadID, t.Project.Visibility == "public", learnTexts+1); err != nil {
		return t, err
	}
	size, words := 0, strings.Builder{}
	for n, v := range t.Texts {
		if size += len(v.Text); n > 0 && (n >= learnTexts || size > learnBytes) {
			t.Texts, t.More = t.Texts[:n], true
			break
		}
		words.WriteString(domain.Shorten(v.Title+" "+v.Text, 160) + " ")
	}
	t.Known, err = s.recall(ctx, []uuid.UUID{project}, words.String(), false, 60)
	return t, err
}

// FinishLearning stores lessons together with the place where reading stopped.
func (s *Service) FinishLearning(ctx context.Context, t LearnTask, lessons []Lesson, source func(Lesson) (LearnText, bool)) ([]Learned, error) {
	owner, err := s.q.GetUser(ctx, t.Project.OwnerID)
	if err != nil {
		return nil, translate(err)
	}
	var out []Learned
	err = s.tx(ctx, codexActor(&owner), func(tx *Tx) error {
		out = nil
		for _, l := range lessons {
			from, ok := source(l)
			if !ok {
				continue
			}
			done, err := tx.learn(ctx, t.Project.ID, t.Policy.Memory, l, from)
			if err != nil {
				return err
			}
			if done != nil {
				out = append(out, *done)
			}
		}
		last := t.Texts[len(t.Texts)-1]
		return tx.SetMemoryMark(ctx, t.Project.ID, last.At, last.Ref)
	})
	return out, err
}

// SkipLearning moves on when the agent cannot read a batch, so one bad text does not stop the memory.
func (s *Service) SkipLearning(ctx context.Context, project uuid.UUID) error {
	t, err := s.StartLearning(ctx, project)
	if err != nil || len(t.Texts) == 0 {
		return err
	}
	last := t.Texts[len(t.Texts)-1]
	return translate(s.q.SetMemoryMark(ctx, project, last.At, last.Ref))
}

// LearnAgain reads new texts right away, or the whole history from the start.
func (s *Service) LearnAgain(ctx context.Context, a *Actor, key string, all bool) error {
	_, err := run(ctx, s, a, "learn", []any{key, all}, func(tx *Tx) (bool, error) {
		p, err := tx.GetProjectByKey(ctx, strings.ToUpper(key))
		if err != nil {
			return false, err
		}
		if _, err := tx.require(ctx, p.ID, ManageMemory); err != nil {
			return false, err
		}
		pol, err := tx.GetPolicy(ctx, p.ID)
		if err != nil || pol.Mode == "off" || pol.Memory == "off" {
			return false, cmpErr(err, domain.Conflict("memory_off", "The agent does not keep the memory of this project. Turn it on in the project settings."))
		}
		if all {
			if err := tx.SetMemoryMark(ctx, p.ID, time.Unix(0, 0).UTC(), ""); err != nil {
				return false, err
			}
		}
		return true, tx.LearnSoon(ctx, p.ID, s.now())
	})
	return err
}
