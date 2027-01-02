package service

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

// Run is one piece of work of the agent; every step is stored at once, so people see it while it happens.
type Run struct {
	db.AgentRun
	Items, Saved int32
	thread       uuid.UUID
	s            *Service
}

func (s *Service) BeginRun(ctx context.Context, arg db.AddRunParams, thread uuid.UUID) (*Run, error) {
	arg.Title = domain.Shorten(arg.Title, 200)
	r, err := s.q.AddRun(ctx, arg)
	if err != nil {
		return nil, translate(err)
	}
	run := &Run{AgentRun: r, thread: thread, s: s}
	return run, run.tell(ctx)
}

func (r *Run) tell(ctx context.Context) error {
	e := db.AddOutboxParams{Kind: "agent", ProjectID: r.ProjectID, IssueID: r.IssueID, ActorID: r.UserID, Data: raw(map[string]any{})}
	if r.Kind == "chat" {
		e = db.AddOutboxParams{Kind: "chat", UserID: r.UserID, ActorID: r.UserID, Data: raw(map[string]any{"thread": r.thread, "message": r.Subject})}
	}
	_, err := r.s.q.AddOutbox(ctx, e)
	return translate(err)
}

// Spend adds tokens at once, so a long run cannot outrun the daily limit unseen.
func (r *Run) Spend(ctx context.Context, in, out int32) error {
	r.TokensIn, r.TokensOut = r.TokensIn+in, r.TokensOut+out
	return translate(r.s.q.SpendRun(ctx, r.ID, r.TokensIn, r.TokensOut))
}

type Step struct {
	id  int64
	run *Run
}

func (r *Run) Step(ctx context.Context, tool, target string, private bool) (Step, error) {
	id, err := r.s.q.AddStep(ctx, r.ID, tool, domain.Shorten(target, 300), private)
	if err != nil {
		return Step{}, translate(err)
	}
	return Step{id, r}, r.tell(ctx)
}

func (t Step) End(ctx context.Context, note string, found int, ok bool) error {
	state := "done"
	if !ok {
		state = "failed"
	}
	if err := t.run.s.q.EndStep(ctx, t.id, state, domain.Shorten(note, 400), int32(min(found, 1<<30))); err != nil {
		return translate(err)
	}
	return t.run.tell(ctx)
}

// End closes the run even when its request is already cancelled.
func (r *Run) End(ctx context.Context, problem string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	state := "done"
	if problem != "" {
		state = "failed"
	}
	if err := r.s.q.EndRun(ctx, db.EndRunParams{ID: r.ID, State: state, Error: problem, Items: r.Items, Saved: r.Saved, TokensIn: r.TokensIn, TokensOut: r.TokensOut}); err != nil {
		return translate(err)
	}
	return r.tell(ctx)
}

type StepView struct {
	Tool    string    `json:"tool"`
	Target  string    `json:"target"`
	Note    string    `json:"note"`
	Found   int32     `json:"found"`
	State   string    `json:"state"`
	Started time.Time `json:"started_at"`
	Seconds float64   `json:"seconds"`
}

type RunView struct {
	ID       uuid.UUID  `json:"id"`
	Kind     string     `json:"kind"`
	State    string     `json:"state"`
	Project  string     `json:"project"`
	Issue    string     `json:"issue"`
	Title    string     `json:"title"`
	Model    string     `json:"model"`
	Error    string     `json:"error"`
	Items    int32      `json:"items"`
	Saved    int32      `json:"saved"`
	Tokens   int64      `json:"tokens"`
	Started  time.Time  `json:"started_at"`
	Finished *time.Time `json:"finished_at"`
	Steps    []StepView `json:"steps" db:"-"`

	Subject *uuid.UUID `json:"-"`
}

func (r RunView) Seconds() int {
	if r.Finished == nil {
		return 0
	}
	return int(r.Finished.Sub(r.Started).Seconds())
}

// Looks counts what the agent opened, without its own thinking.
func (r RunView) Looks() int {
	n := 0
	for _, s := range r.Steps {
		if s.Tool != "think" {
			n++
		}
	}
	return n
}

const runSelect = `select r.id, r.kind, r.state, coalesce(p.key, '') as project, coalesce(ip.key || '-' || i.number, '') as issue, r.title, r.model, r.error, r.items, r.saved, (r.tokens_in + r.tokens_out)::bigint as tokens, r.started_at as started, r.finished_at as finished, r.subject
	from agent_runs r left join projects p on p.id = r.project_id left join issues i on i.id = r.issue_id left join projects ip on ip.id = i.project_id`

// steps fills runs; what the agent saw in a private repository stays with people who may read it.
func (s *Service) steps(ctx context.Context, runs []RunView, reader bool) ([]RunView, error) {
	at := map[uuid.UUID]int{}
	ids := make([]uuid.UUID, len(runs))
	for n := range runs {
		runs[n].Steps, ids[n], at[runs[n].ID] = []StepView{}, runs[n].ID, n
	}
	rows, _ := s.pool.Query(ctx, `select t.run_id, t.tool, t.target, t.note, t.found, t.state, t.started_at as started, extract(epoch from coalesce(t.finished_at, now()) - t.started_at)::float8 as seconds
		from agent_steps t where t.run_id = any ($1) and ($2 or not t.private) order by t.id`, ids, reader)
	type row struct {
		RunID uuid.UUID
		StepView
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[row])
	for _, r := range list {
		run := &runs[at[r.RunID]]
		run.Steps = append(run.Steps, r.StepView)
	}
	return runs, translate(err)
}

// ChatRuns returns the work behind the answers of one chat, keyed by the answer.
func (s *Service) ChatRuns(ctx context.Context, a *Actor, thread uuid.UUID) (map[uuid.UUID]RunView, error) {
	if err := s.mayChat(a); err != nil {
		return nil, err
	}
	runs, err := many[RunView](ctx, s.pool, runSelect+` where r.kind = 'chat' and r.user_id = $1 and r.subject in (select id from chat_messages where thread_id = $2) order by r.started_at`, a.User.ID, thread)
	if err != nil {
		return nil, err
	}
	if runs, err = s.steps(ctx, runs, true); err != nil {
		return nil, err
	}
	out := map[uuid.UUID]RunView{}
	for _, r := range runs {
		out[*r.Subject] = r
	}
	return out, nil
}

// IssueRuns shows members what the agent did for an issue.
func (s *Service) IssueRuns(ctx context.Context, a *Actor, ref string, limit int) ([]RunView, error) {
	i, x, err := s.readable(ctx, a, ref, ReadAnalysis)
	if err != nil {
		return nil, err
	}
	if x.Role < domain.RoleMember {
		return []RunView{}, nil
	}
	runs, err := many[RunView](ctx, s.pool, runSelect+` where r.issue_id = $1 order by r.started_at desc limit $2`, i.ID, limit)
	if err != nil {
		return nil, err
	}
	return s.steps(ctx, runs, s.readsCode(ctx, a, x))
}

func (s *Service) readsCode(ctx context.Context, a *Actor, x Access) bool {
	r, err := s.q.MainRepository(ctx, x.Project.ID)
	return err != nil || codeReader(a, x, r.Private, r.Audience)
}

// Runs is the feed of the agent: own chats and projects where the person is a member.
func (s *Service) Runs(ctx context.Context, a *Actor, key string, limit int) ([]RunView, error) {
	if err := a.interactive(false); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	runs, err := many[RunView](ctx, s.pool, runSelect+` left join members m on m.project_id = r.project_id and m.user_id = $1
		where ((r.kind = 'chat' and r.user_id = $1) or (r.kind <> 'chat' and (p.owner_id = $1 or m.role in ('member', 'maintainer')))) and ($2 = '' or p.key = $2) and i.hidden_at is null
		order by (r.state = 'running') desc, r.started_at desc limit $3`, a.User.ID, key, limit)
	if err != nil {
		return nil, err
	}
	open, closed := []RunView{}, []RunView{}
	reads := map[string]bool{"": true}
	for _, r := range runs {
		ok, seen := reads[r.Project]
		if !seen {
			x, err := s.Project(ctx, a, r.Project)
			ok = err == nil && s.readsCode(ctx, a, x)
			reads[r.Project] = ok
		}
		if ok || r.Kind == "chat" {
			open = append(open, r)
		} else {
			closed = append(closed, r)
		}
	}
	if open, err = s.steps(ctx, open, true); err != nil {
		return nil, err
	}
	if closed, err = s.steps(ctx, closed, false); err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]RunView{}
	for _, r := range append(open, closed...) {
		byID[r.ID] = r
	}
	for n := range runs {
		runs[n] = byID[runs[n].ID]
	}
	return runs, nil
}

// AgentPlace is one project as the agent sees it during a run.
type AgentPlace struct {
	Calibration    []Calibration
	ID             uuid.UUID
	Key            string
	Name           string
	Text           string
	Labels         []string
	CanCreateLabel bool
	Public         bool
	Rules          string
	Memory         string
	Repository     *db.Repository
	Folders        []string
}

// Places describes projects for the agent; code opens only when the policy and the person both allow it.
func (s *Service) Places(ctx context.Context, a *Actor, ids []uuid.UUID) ([]AgentPlace, error) {
	out := []AgentPlace{}
	for _, id := range ids {
		p, err := s.q.GetProject(ctx, id)
		if err != nil {
			return nil, translate(err)
		}
		pol, err := s.q.GetPolicy(ctx, id)
		if err != nil {
			return nil, translate(err)
		}
		v := AgentPlace{ID: id, Key: p.Key, Name: p.Name, Public: p.Visibility == "public", Text: domain.Shorten(p.Description, 1500), Labels: []string{}, Rules: pol.Rules, Memory: pol.Memory, Folders: pol.Directories}
		if a.User != nil {
			x, err := s.projectAccess(ctx, a, p)
			if err != nil {
				return nil, err
			}
			v.CanCreateLabel = x.Can(Configure)
			if x.Member {
				if v.Calibration, err = s.calibration(ctx, id); err != nil {
					return nil, err
				}
			}
		}
		labels, err := s.q.ListLabels(ctx, id)
		if err != nil {
			return nil, translate(err)
		}
		for _, l := range labels {
			v.Labels = append(v.Labels, l.Name)
		}
		if pol.ReadCode {
			x, err := s.projectAccess(ctx, a, p)
			if err != nil {
				return nil, err
			}
			if r, err := s.q.MainRepository(ctx, id); err == nil && codeReader(a, x, r.Private, r.Audience) {
				if pol.Branch != "" {
					r.Branch = pol.Branch
				}
				v.Repository = &r
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// Recall gives the agent decisions of the projects that let it keep them; a guest gets only open ones.
func (s *Service) Recall(ctx context.Context, a *Actor, places []AgentPlace, text string, limit int) ([]Memory, error) {
	var ids []uuid.UUID
	for _, p := range places {
		if p.Memory != "off" {
			ids = append(ids, p.ID)
		}
	}
	return s.recall(ctx, ids, text, a.User == nil, limit)
}

// Similar finds issues that share words with a text, seen with the eyes of the actor.
func (s *Service) Similar(ctx context.Context, a *Actor, places []AgentPlace, text string, limit int) ([]Candidate, error) {
	var ids []uuid.UUID
	for _, p := range places {
		ids = append(ids, p.ID)
	}
	list, err := s.candidates(ctx, a.ID(), ids, uuid.Nil, text, limit)
	if err != nil || a.User != nil {
		return list, err
	}
	out := list[:0]
	for _, c := range list {
		if _, err := s.Card(ctx, a, c.Key()); err == nil {
			out = append(out, c)
		}
	}
	return out, nil
}

// Said is a comment as the agent reads it.
type Said struct {
	Author string `json:"author"`
	Date   string `json:"date"`
	Text   string `json:"text"`
}

func (s *Service) Discussion(ctx context.Context, a *Actor, ref string, limit int) ([]Said, error) {
	list, err := s.Comments(ctx, a, ref, time.Time{}, 0)
	if err != nil {
		return nil, err
	}
	out := []Said{}
	for _, c := range list[max(0, len(list)-limit):] {
		out = append(out, Said{c.Author, c.CreatedAt.Format("2006-01-02"), domain.Shorten(c.Body, 3000)})
	}
	return out, nil
}
