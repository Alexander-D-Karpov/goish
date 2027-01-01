package service

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

const (
	JobAnalysis = "analysis"
	JobChat     = "chat"
	JobPlan     = "plan"
	JobMemory   = "memory"
)

// The administrator changes both on the Codex page.
const (
	DefaultModel  = "gpt-6.3-astra"
	DefaultEffort = "medium"
)

// leads tells whether a person runs the project: only their texts start the agent without a question.
func (tx *Tx) leads(ctx context.Context, project, user uuid.UUID) (bool, error) {
	var yes bool
	err := tx.QueryRow(ctx, `select u.is_admin or p.owner_id = u.id or exists (select 1 from members m where m.project_id = p.id and m.user_id = u.id and m.role = 'maintainer') from projects p, users u where p.id = $1 and u.id = $2`, project, user).Scan(&yes)
	return yes, err
}

// mayStart keeps the agent away from texts of other people until a maintainer allows it for the issue.
func (tx *Tx) mayStart(ctx context.Context, i db.Issue) (bool, error) {
	if tx.actor.User == nil || i.AnalysisState == "needs_approval" {
		return false, nil
	}
	if ok, err := tx.leads(ctx, i.ProjectID, tx.actor.User.ID); err != nil || !ok || i.AnalysisState != "skipped" {
		return ok, err
	}
	return tx.leads(ctx, i.ProjectID, i.AuthorID)
}

// queueAnalysis stores the job together with the issue, so none is ever lost.
func (tx *Tx) queueAnalysis(ctx context.Context, i db.Issue, approved bool) (string, error) {
	return tx.queueRequested(ctx, i, approved, tx.actor.ID(), nil)
}

func (tx *Tx) queueRequested(ctx context.Context, i db.Issue, approved bool, requester *uuid.UUID, feedback json.RawMessage) (string, error) {
	p, err := tx.GetPolicy(ctx, i.ProjectID)
	if err != nil || p.Mode == "off" || (tx.actor.Source == domain.SourceCodex && tx.actor.User != nil) || (tx.actor.Client == chatClient && !approved) || i.Type == domain.TypeEpic || i.Type == domain.TypeStory || i.Type == domain.TypeSubtask {
		return "skipped", nil
	}
	if !approved {
		if approved, err = tx.mayStart(ctx, i); err != nil {
			return "", err
		}
		if !approved {
			return "needs_approval", nil
		}
	}
	settings, err := tx.s.codexSettings(ctx, tx.Queries)
	if err != nil {
		return "", err
	}
	an, err := tx.AddAnalysis(ctx, db.AddAnalysisParams{IssueID: i.ID, ProjectID: i.ProjectID, SourceHash: sourceHash(i, ""), Generation: settings.Generation, RequestedBy: requester, Feedback: feedback})
	if err != nil {
		return "", err
	}
	state := "queued"
	if settings.Paused || !settings.Connected {
		state = "paused"
	}
	if state == "queued" {
		err = tx.enqueue(ctx, JobAnalysis, an.ID.String(), map[string]any{"analysis": an.ID}, 3)
	}
	return state, err
}

func (tx *Tx) enqueue(ctx context.Context, kind, key string, payload any, tries int32) error {
	return tx.Enqueue(ctx, kind, key, raw(payload), tx.s.now(), tries)
}

func (tx *Tx) reanalyse(ctx context.Context, i db.Issue, approved bool) error {
	requester := tx.actor.ID()
	var feedback json.RawMessage
	if approved {
		an, err := tx.LatestAnalysis(ctx, i.ID)
		if err != nil {
			return err
		}
		requester, feedback = an.RequestedBy, an.Feedback
	}
	state, err := tx.queueRequested(ctx, i, approved, requester, feedback)
	if err != nil || state == "skipped" {
		return err
	}
	return tx.SetAnalysisState(ctx, i.ID, state)
}

type AnalysisView struct {
	CanRevise  bool             `json:"can_revise"`
	Feedback   *RevisionRequest `json:"feedback,omitempty"`
	State      string           `json:"state"`
	Error      string           `json:"error,omitempty"`
	Revision   int32            `json:"revision,omitempty"`
	Result     *domain.Draft    `json:"result,omitempty"`
	Note       *domain.CodeNote `json:"note,omitempty"`
	Applied    []string         `json:"applied"`
	Offered    []string         `json:"offered"`
	Links      []LinkOffer      `json:"links"`
	SHA        string           `json:"sha,omitempty"`
	FinishedAt *time.Time       `json:"finished_at,omitempty"`
	CanRun     bool             `json:"can_run"`
}

type LinkOffer struct {
	domain.DraftLink
	Title  string `json:"title"`
	Closed bool   `json:"closed"`
	Same   bool   `json:"same_project"`
}

func (s *Service) Analysis(ctx context.Context, a *Actor, ref string) (AnalysisView, error) {
	out := AnalysisView{Applied: []string{}, Offered: []string{}, Links: []LinkOffer{}}
	i, x, err := s.readable(ctx, a, ref, ReadAnalysis)
	if err != nil {
		return out, err
	}
	out.State, out.CanRun = i.AnalysisState, x.Can(RunAnalysis)
	an, err := s.q.LatestAnalysis(ctx, i.ID)
	if err != nil {
		return out, nil
	}
	out.Revision, out.FinishedAt = an.Revision, an.FinishedAt
	if out.CanRun && x.Can(EditIssue) {
		out.CanRevise = !slices.Contains([]string{"queued", "running", "paused", "needs_approval"}, out.State)
		if len(an.Feedback) > 0 {
			out.Feedback = decode[*RevisionRequest](an.Feedback)
		}
	}
	if x.Role >= domain.RoleMaintainer {
		out.Error = an.Error
	}
	if len(an.Result) == 0 {
		return out, nil
	}
	d := decode[domain.Draft](an.Result)
	if !x.Member {
		d.Links, d.Evidence = nil, nil
	}
	out.Applied = an.Applied
	if x.Role >= domain.RoleMember {
		out.Offered = s.offered(ctx, i, d, an.Applied)
	}
	if err := s.offerLinks(ctx, a, i, x, d, &out); err != nil {
		return out, err
	}
	d.Links = nil
	repo, err := s.q.MainRepository(ctx, x.Project.ID)
	reads := err == nil && codeReader(a, x, repo.Private, repo.Audience)
	if !reads {
		d.Evidence = nil
	}
	if reads && len(an.PrivateNote) > 0 && string(an.PrivateNote) != "null" {
		note := decode[domain.CodeNote](an.PrivateNote)
		out.Note = &note
	}
	if reads {
		out.SHA = an.Sha
		for _, list := range [][]domain.Evidence{d.Evidence, noteEvidence(out.Note)} {
			for n := range list {
				list[n].URL = s.fileURL(repo, an.Sha, list[n])
			}
		}
	}
	out.Result = &d
	return out, nil
}

func noteEvidence(n *domain.CodeNote) []domain.Evidence {
	if n == nil {
		return nil
	}
	return n.Evidence
}

// offered lists prepared fields that differ from the issue and wait for a person.
func (s *Service) offered(_ context.Context, i db.Issue, d domain.Draft, applied []string) []string {
	out := []string{}
	add := func(field string, differs bool) {
		if differs && !slices.Contains(applied, field) {
			out = append(out, field)
		}
	}
	add("title", d.Title != i.Title)
	add("type", d.Type != i.Type && isWork(i.Type))
	add("body", d.Markdown() != i.Body)
	add("priority", d.Priority != i.Priority && d.Priority != "none")
	add("severity", d.Severity != "" && d.Severity != deref(i.Severity) && i.Type == domain.TypeBug)
	if d.Estimate != nil {
		was := estimateOf(i)
		add("estimate", was == nil || was.Likely != d.Estimate.Likely || was.Min != d.Estimate.Min || was.Max != d.Estimate.Max)
	}
	add("checklist", len(d.Checklist) > 0)
	return out
}

func (s *Service) offerLinks(ctx context.Context, a *Actor, i db.Issue, x Access, d domain.Draft, out *AnalysisView) error {
	if len(d.Links) == 0 {
		return nil
	}
	gone, err := s.q.Dismissed(ctx, i.ID)
	if err != nil {
		return translate(err)
	}
	links, err := s.q.IssueLinks(ctx, i.ID, a.ID(), a.reach(ScopeIssuesRead))
	if err != nil {
		return translate(err)
	}
	for _, l := range d.Links {
		if slices.ContainsFunc(gone, func(g db.DismissedRow) bool { return g.Key == l.Key && g.Relation == l.Relation }) ||
			slices.ContainsFunc(links, func(h db.IssueLinksRow) bool { return refOf(h.Key, h.Number) == l.Key }) {
			continue
		}
		c, err := s.Card(ctx, a, l.Key)
		if err != nil {
			continue
		}
		out.Links = append(out.Links, LinkOffer{l, c.Title, c.ClosedAt != nil, c.Project == x.Project.Key})
	}
	return nil
}

func (s *Service) RerunAnalysis(ctx context.Context, a *Actor, ref string) (IssueRef, error) {
	return run(ctx, s, a, "rerun_analysis", ref, func(tx *Tx) (IssueRef, error) {
		i, x, err := tx.lock(ctx, ref, RunAnalysis, -1)
		if err != nil {
			return IssueRef{}, err
		}
		if i.AnalysisState == "queued" || i.AnalysisState == "running" {
			return tx.s.issueRef(x.Project, i), nil
		}
		return tx.startRequested(ctx, i, x, nil)
	})
}

func (tx *Tx) startRequested(ctx context.Context, i db.Issue, x Access, feedback json.RawMessage) (IssueRef, error) {
	state, err := tx.queueRequested(ctx, i, true, tx.actor.ID(), feedback)
	if err != nil {
		return IssueRef{}, err
	}
	if state == "skipped" {
		return IssueRef{}, domain.Conflict("analysis_off", "Codex is off for this project")
	}
	if err := tx.SetAnalysisState(ctx, i.ID, state); err != nil {
		return IssueRef{}, err
	}
	return tx.s.issueRef(x.Project, i), tx.signal(ctx, i, "analysis")
}

// signal refreshes open pages without a history entry.
func (tx *Tx) signal(ctx context.Context, i db.Issue, change string) error {
	_, err := tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "issue", ProjectID: &i.ProjectID, IssueID: &i.ID, ActorID: tx.actor.ID(), Version: i.Version, Data: raw(map[string]any{"change": change})})
	return err
}

type Candidate struct {
	ID         uuid.UUID
	Project    string
	ProjectID  uuid.UUID
	Number     int32
	Title      string
	Body       string
	Type       string
	Status     string
	Priority   string
	Resolution *string
	Note       string
	EstLikely  *int32
	ClosedAt   *time.Time
}

func (c Candidate) Key() string { return refOf(c.Project, c.Number) }

func (s *Service) candidates(ctx context.Context, viewer *uuid.UUID, projects []uuid.UUID, except uuid.UUID, text string, limit int) ([]Candidate, error) {
	words := anyWord(text)
	if words == "" {
		return nil, nil
	}
	return many[Candidate](ctx, s.pool, `with q as (select websearch_to_tsquery('russian', $4) || websearch_to_tsquery('english', $4) || websearch_to_tsquery('simple', $4) as q),
		found as (select i.id, ts_rank(i.search, q.q) as rank from issues i, q where i.project_id = any ($2) and i.project_id in (select visible_projects($1, null)) and i.id <> $3 and i.hidden_at is null and i.search @@ q.q order by rank desc, i.id limit $5)
		select i.id, p.key as project, p.id as project_id, i.number, i.title, left(i.body, 1200) as body, i.type, coalesce(s.name, i.intake) as status, i.priority, i.resolution, left(i.resolution_note, 600) as note, i.est_likely, i.closed_at
		from found f join issues i on i.id = f.id join projects p on p.id = i.project_id left join project_statuses s on s.id = i.status_id order by f.rank desc, i.id`, viewer, projects, except, words, limit)
}

// Task is the whole input of one analysis; Codex never sees anything else.
type Task struct {
	Analysis   db.Analysis
	Issue      db.Issue
	Project    db.Project
	Policy     db.AnalysisPolicy
	Repository *db.Repository
	Labels     []db.Label
	Statuses   []db.ProjectStatus
	Replies    []string
	Report     map[string]string
	Candidates []Candidate
	Key        string
	Wait       time.Duration
	Skip       string
}

// StartAnalysis checks limits and collects data right before the call.
func (s *Service) StartAnalysis(ctx context.Context, id uuid.UUID) (Task, error) {
	var t Task
	var err error
	if t.Analysis, err = s.q.GetAnalysis(ctx, id); err != nil {
		return t, translate(err)
	}
	if t.Issue, err = s.q.GetIssue(ctx, t.Analysis.IssueID); err != nil {
		return t, translate(err)
	}
	if t.Project, err = s.q.GetProject(ctx, t.Issue.ProjectID); err != nil {
		return t, translate(err)
	}
	if t.Policy, err = s.q.GetPolicy(ctx, t.Project.ID); err != nil {
		return t, translate(err)
	}
	latest, err := s.q.LatestAnalysis(ctx, t.Issue.ID)
	if err != nil {
		return t, translate(err)
	}
	if latest.ID != id || t.Policy.Mode == "off" || t.Issue.HiddenAt != nil || t.Project.ArchivedAt != nil {
		t.Skip = "outdated"
		return t, nil
	}
	settings, err := s.codexSettings(ctx, s.q)
	if err != nil {
		return t, err
	}
	if settings.Paused || !settings.Connected {
		t.Skip = "paused"
		return t, nil
	}
	if settings.Generation != t.Analysis.Generation {
		t.Skip = "renewed"
		return t, s.tx(ctx, codexActor(nil), func(tx *Tx) error { return tx.reanalyse(ctx, t.Issue, true) })
	}
	busy, err := s.q.RunningIn(ctx, t.Project.ID)
	if err != nil {
		return t, translate(err)
	}
	if busy > 0 {
		t.Wait = 15 * time.Second
		return t, nil
	}
	if t.Wait, err = s.untilLimit(ctx, t.Policy, settings, t.Analysis.RequestedBy); err != nil || t.Wait > 0 {
		return t, err
	}
	return t, s.collect(ctx, &t)
}

func (s *Service) collect(ctx context.Context, t *Task) (err error) {
	t.Key = refOf(t.Project.Key, t.Issue.Number)
	if t.Labels, err = s.q.ListLabels(ctx, t.Project.ID); err != nil {
		return translate(err)
	}
	if t.Statuses, err = s.q.ListStatuses(ctx, t.Project.ID); err != nil {
		return translate(err)
	}
	rows, _ := s.pool.Query(ctx, `select body from comments where issue_id = $1 and author_id = $2 and hidden_at is null and kind = 'comment' order by created_at desc limit 5`, t.Issue.ID, t.Issue.AuthorID)
	if t.Replies, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return translate(err)
	}
	if t.Issue.SourceText == "" {
		t.Issue.SourceText = t.Issue.Body
	}
	t.Report = decode[struct {
		Fields map[string]string `json:"fields"`
	}](t.Issue.Report).Fields
	pool := []uuid.UUID{t.Project.ID}
	if t.Policy.ReadProjects {
		rows, _ := s.pool.Query(ctx, `select id from projects where owner_id = $1 and visibility = 'public' and archived_at is null and id <> $2 limit 50`, t.Project.OwnerID, t.Project.ID)
		others, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return translate(err)
		}
		pool = append(pool, others...)
	}
	if t.Candidates, err = s.candidates(ctx, &t.Project.OwnerID, pool, t.Issue.ID, t.Issue.Title+" "+t.Issue.SourceText, 20); err != nil {
		return err
	}
	if t.Policy.ReadCode {
		if r, err := s.q.MainRepository(ctx, t.Project.ID); err == nil {
			if t.Policy.Branch != "" {
				r.Branch = t.Policy.Branch
			}
			t.Repository = &r
		}
	}
	return s.tx(ctx, codexActor(nil), func(tx *Tx) error {
		if err := tx.Queries.StartAnalysis(ctx, t.Analysis.ID); err != nil {
			return err
		}
		if err := tx.SetAnalysisState(ctx, t.Issue.ID, "running"); err != nil {
			return err
		}
		return tx.signal(ctx, t.Issue, "analysis")
	})
}

func codexActor(owner *db.User) *Actor {
	return &Actor{User: owner, Source: domain.SourceCodex, Client: "Codex"}
}

type Outcome struct {
	State     string
	Error     string
	Draft     *domain.Draft
	Note      *domain.CodeNote
	Used      []uuid.UUID
	SHA       string
	TokensIn  int32
	TokensOut int32
}

// FinishAnalysis applies a checked result unless the source changed meanwhile.
func (s *Service) FinishAnalysis(ctx context.Context, id uuid.UUID, out Outcome) error {
	an, err := s.q.GetAnalysis(ctx, id)
	if err != nil {
		return translate(err)
	}
	p, err := s.q.GetProject(ctx, an.ProjectID)
	if err != nil {
		return translate(err)
	}
	owner, err := s.q.GetUser(ctx, p.OwnerID)
	if err != nil {
		return translate(err)
	}
	return s.tx(ctx, codexActor(&owner), func(tx *Tx) error {
		x, err := tx.access(ctx, p.ID)
		if err != nil {
			return err
		}
		i, err := tx.LockIssue(ctx, an.IssueID)
		if err != nil {
			return err
		}
		policy, err := tx.GetPolicy(ctx, p.ID)
		if err != nil {
			return err
		}
		latest, err := tx.LatestAnalysis(ctx, i.ID)
		if err != nil {
			return err
		}
		applied := []string{}
		usable := out.Draft != nil && latest.ID == id && i.HiddenAt == nil && x.Project.ArchivedAt == nil && policy.Mode != "off" && bytes.Equal(an.SourceHash, sourceHash(i, ""))
		if len(an.Feedback) > 0 && decode[RevisionRequest](an.Feedback).Version != i.Version {
			usable = false
		}
		if out.Draft != nil && !usable {
			out.State, out.Draft, out.Note = "skipped", nil, nil
		}
		finish := func() error {
			return tx.Queries.FinishAnalysis(ctx, db.FinishAnalysisParams{ID: id, State: out.State, Error: out.Error, Result: raw(out.Draft), PrivateNote: raw(out.Note), Applied: applied, Sha: out.SHA, TokensIn: out.TokensIn, TokensOut: out.TokensOut})
		}
		if !usable {
			if err := finish(); err != nil || latest.ID != id {
				return err
			}
			if err := tx.SetAnalysisState(ctx, i.ID, out.State); err != nil {
				return err
			}
			return tx.signal(ctx, i, "analysis")
		}
		if policy.Mode == "auto" {
			if applied, err = tx.applyAutomatically(ctx, x, policy, &i, *out.Draft, out.Note, len(an.Feedback) > 0); err != nil {
				return err
			}
		}
		if err := finish(); err != nil {
			return err
		}
		if err := tx.UseMemories(ctx, i.ID, out.Used); err != nil {
			return err
		}
		i.AnalysisState = out.State
		if i, err = tx.save(ctx, i); err != nil {
			return err
		}
		return tx.record(ctx, i, "prepared", map[string]any{"applied": applied, "suggested": policy.Mode != "auto"})
	})
}

// PauseAnalysis parks a job until the administrator reconnects or resumes Codex.
func (s *Service) PauseAnalysis(ctx context.Context, issue uuid.UUID) error {
	return s.WaitAnalysis(ctx, issue, "paused")
}

// CodexLost stops the queue after the provider rejected the account.
func (s *Service) CodexLost(ctx context.Context, issue uuid.UUID, reason string) error {
	if err := s.PauseAnalysis(ctx, issue); err != nil {
		return err
	}
	_, err := s.ChangeCodex(ctx, &Actor{Source: domain.SourceSystem}, "lost", func(c *CodexSettings) { c.Connected, c.LastError = false, reason })
	return err
}

// WaitAnalysis frees the slot of the project while a run waits for the next try.
func (s *Service) WaitAnalysis(ctx context.Context, issue uuid.UUID, state string) error {
	if _, err := s.pool.Exec(ctx, `update analyses set state = 'queued', started_at = null where issue_id = $1 and state = 'running'`, issue); err != nil {
		return translate(err)
	}
	return translate(s.q.SetAnalysisState(ctx, issue, state))
}
