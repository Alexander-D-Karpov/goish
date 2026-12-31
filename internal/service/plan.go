package service

import (
	"context"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

// PlanJob is a decomposition that Codex prepares and a person edits before anything is created.
type PlanJob struct {
	State     string     `json:"state" jsonschema:"queued, ready or failed"`
	Error     string     `json:"error,omitempty"`
	Summary   string     `json:"summary"`
	Items     []TreeNode `json:"items"`
	Questions []string   `json:"questions"`
	Decisions []string   `json:"decisions,omitempty"`
}

func (s *Service) RequestPlan(ctx context.Context, a *Actor, ref, hint string) (PlanJob, error) {
	return run(ctx, s, a, "request_plan", hint, func(tx *Tx) (PlanJob, error) {
		i, _, err := tx.lock(ctx, ref, RunAnalysis, -1)
		if err != nil {
			return PlanJob{}, err
		}
		if i.Type == domain.TypeSubtask || i.Intake != domain.IntakeAccepted {
			return PlanJob{}, domain.Invalid("ref", "Choose an accepted epic, story or issue")
		}
		p, err := tx.GetPolicy(ctx, i.ProjectID)
		if err != nil {
			return PlanJob{}, err
		}
		if p.Mode == "off" {
			return PlanJob{}, domain.Conflict("analysis_off", "Codex is off for this project")
		}
		if err := tx.SavePlan(ctx, i.ID, a.User.ID, domain.Shorten(hint, 2000)); err != nil {
			return PlanJob{}, err
		}
		return PlanJob{State: "queued", Items: []TreeNode{}}, tx.enqueue(ctx, JobPlan, i.ID.String(), map[string]any{"issue": i.ID}, 2)
	})
}

func (s *Service) Plan(ctx context.Context, a *Actor, ref string) (PlanJob, error) {
	i, x, err := s.readable(ctx, a, ref, ReadAnalysis)
	if err != nil {
		return PlanJob{}, err
	}
	if x.Role < domain.RoleMember {
		return PlanJob{}, domain.ErrForbidden
	}
	p, err := s.q.GetPlan(ctx, i.ID)
	if err != nil {
		return PlanJob{}, translate(err)
	}
	out := decode[PlanJob](p.Result)
	out.State, out.Error = p.State, p.Error
	if out.Items == nil {
		out.Items = []TreeNode{}
	}
	return out, nil
}

// PlanTask collects the issue, its children and similar work for one decomposition.
type PlanTask struct {
	Plan       db.Plan
	User       db.User
	Issue      db.Issue
	Project    db.Project
	Children   []db.ChildrenRow
	Candidates []Candidate
	Key        string
}

func (s *Service) StartPlan(ctx context.Context, issue uuid.UUID) (PlanTask, error) {
	var t PlanTask
	var err error
	if t.Plan, err = s.q.GetPlan(ctx, issue); err != nil {
		return t, translate(err)
	}
	if t.Issue, err = s.q.GetIssue(ctx, issue); err != nil {
		return t, translate(err)
	}
	if t.Project, err = s.q.GetProject(ctx, t.Issue.ProjectID); err != nil {
		return t, translate(err)
	}
	if t.User, err = s.q.GetUser(ctx, t.Plan.UserID); err != nil {
		return t, translate(err)
	}
	t.Key = refOf(t.Project.Key, t.Issue.Number)
	if t.Children, err = s.q.Children(ctx, &issue); err != nil {
		return t, translate(err)
	}
	t.Candidates, err = s.candidates(ctx, &t.Project.OwnerID, []uuid.UUID{t.Project.ID}, issue, t.Issue.Title+" "+t.Issue.Body, 10)
	return t, err
}

// FinishPlan stores the proposal; creating issues stays a separate decision.
func (s *Service) FinishPlan(ctx context.Context, t PlanTask, result *PlanJob, used []uuid.UUID, problem string) error {
	state := "ready"
	if result == nil {
		state = "failed"
	}
	return s.tx(ctx, codexActor(nil), func(tx *Tx) error {
		if err := tx.Queries.FinishPlan(ctx, t.Issue.ID, state, problem, raw(result)); err != nil {
			return err
		}
		if err := tx.UseMemories(ctx, t.Issue.ID, used); err != nil {
			return err
		}
		return tx.signal(ctx, t.Issue, "plan")
	})
}

// ItemToIssue replaces a checklist line with a linked child issue.
func (s *Service) ItemToIssue(ctx context.Context, a *Actor, id uuid.UUID) (IssueRef, error) {
	return run(ctx, s, a, "item_to_issue", id, func(tx *Tx) (IssueRef, error) {
		c, err := tx.GetChecklistItem(ctx, id)
		if err != nil {
			return IssueRef{}, err
		}
		i, x, err := tx.lock(ctx, c.IssueID.String(), EditIssue, -1)
		if err != nil {
			return IssueRef{}, err
		}
		if c, err = tx.LockChecklistItem(ctx, id); err != nil {
			return IssueRef{}, err
		}
		if c.ChildID != nil || c.DeletedAt != nil {
			return IssueRef{}, domain.Conflict("linked_item", "This item already has an issue")
		}
		in := CreateIssue{Title: domain.Shorten(c.Text, 200), Type: domain.TypeSubtask, Parent: i.ID.String()}
		if !mayContain(i.Type, domain.TypeSubtask) {
			in.Type = domain.TypeTask
		}
		if !mayContain(i.Type, in.Type) {
			return IssueRef{}, domain.Invalid("ref", "A subtask cannot have child issues")
		}
		child, err := tx.createIssue(ctx, x, in)
		if err != nil {
			return IssueRef{}, err
		}
		if _, err := tx.saveItem(ctx, c, func(c *db.ChecklistItem) { c.ChildID = &child.ID }); err != nil {
			return IssueRef{}, err
		}
		return s.issueRef(x.Project, child), tx.record(ctx, i, "checklist", map[string]any{"text": c.Text, "child": child.ID})
	})
}

type ProjectTemplate struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Statuses []string `json:"statuses"`
}

func Templates() []ProjectTemplate {
	t := ProjectTemplate{ID: "development-v1", Name: "Development"}
	for _, st := range developmentStatuses {
		t.Statuses = append(t.Statuses, st.name)
	}
	return []ProjectTemplate{t}
}

func (s *Service) ReportTemplates(ctx context.Context, a *Actor, key string) ([]ReportTemplate, error) {
	x, err := s.Allowed(ctx, a, key, ReadProject)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListTemplates(ctx, x.Project.ID)
	out := make([]ReportTemplate, 0, len(rows))
	for _, t := range rows {
		out = append(out, ReportTemplate{t.Kind, t.Version, decode[[]TemplateField](t.Fields)})
	}
	return out, translate(err)
}

func (s *Service) RetryJob(ctx context.Context, a *Actor, id int64) error {
	if err := a.admin(false); err != nil {
		return err
	}
	n, err := s.q.RestartJob(ctx, id)
	if err != nil || n == 0 {
		return cmpErr(translate(err), domain.ErrNotFound)
	}
	return nil
}
