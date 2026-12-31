package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

func isWork(t string) bool { return domain.In(domain.WorkTypes, t) }

// mayContain is the whole hierarchy: epic, story, work item, subtask.
func mayContain(parent, child string) bool {
	switch child {
	case domain.TypeEpic:
		return false
	case domain.TypeStory:
		return parent == domain.TypeEpic
	case domain.TypeSubtask:
		return isWork(parent)
	}
	return parent == domain.TypeEpic || parent == domain.TypeStory
}

func (tx *Tx) parent(ctx context.Context, p db.Project, ref string) (db.Issue, error) {
	i, err := tx.s.issueByRef(ctx, tx.Queries, ref)
	if err != nil || i.ProjectID != p.ID || i.HiddenAt != nil || i.Intake != domain.IntakeAccepted {
		return i, domain.Invalid("parent", "Choose an issue of this project")
	}
	return tx.LockIssue(ctx, i.ID)
}

// checkTree verifies both directions; the strict order of types also rules out cycles.
func (tx *Tx) checkTree(ctx context.Context, i db.Issue) error {
	if i.ParentID == nil {
		if i.Type == domain.TypeSubtask {
			return domain.Invalid("parent", "A subtask needs a parent issue")
		}
	} else {
		p, err := tx.LockIssue(ctx, *i.ParentID)
		if err != nil {
			return err
		}
		if !mayContain(p.Type, i.Type) {
			return domain.Invalid("parent", "This type cannot be placed under the chosen parent")
		}
	}
	children, err := tx.Children(ctx, &i.ID)
	if err != nil {
		return err
	}
	for _, c := range children {
		if !mayContain(i.Type, c.Type) {
			return domain.Invalid("type", "The child issues do not fit under this type")
		}
	}
	return nil
}

type SetParent struct {
	Version  int64      `json:"version"`
	Parent   *string    `json:"parent" jsonschema:"key of the new parent, empty to detach"`
	Type     string     `json:"type,omitempty" jsonschema:"new type when the current one does not fit"`
	StatusID *uuid.UUID `json:"status_id,omitempty"`
	Group    string     `json:"group,omitempty"`
}

func (s *Service) SetParent(ctx context.Context, a *Actor, ref string, in SetParent) (IssueRef, error) {
	return run(ctx, s, a, "set_parent", in, func(tx *Tx) (IssueRef, error) {
		if in.StatusID != nil || in.Group != "" {
			m, err := tx.move(ctx, ref, Move{Version: in.Version, StatusID: in.StatusID, Group: in.Group})
			if err != nil {
				return IssueRef{}, err
			}
			in.Version = m.Version
		}
		i, x, err := tx.lock(ctx, ref, EditIssue, in.Version)
		if err != nil {
			return IssueRef{}, err
		}
		was := i.ParentID
		i.ParentID = nil
		if key := deref(in.Parent); key != "" {
			p, err := tx.parent(ctx, x.Project, key)
			if err != nil {
				return IssueRef{}, err
			}
			i.ParentID = &p.ID
		}
		if in.Type != "" {
			if !domain.In(domain.Types, in.Type) {
				return IssueRef{}, domain.Invalid("type", "Choose a type from the list")
			}
			i.Type = in.Type
		}
		if err := tx.checkTree(ctx, i); err != nil {
			return IssueRef{}, err
		}
		if i, err = tx.save(ctx, i); err != nil {
			return IssueRef{}, err
		}
		return s.issueRef(x.Project, i), tx.record(ctx, i, "parent", map[string]any{"from": was, "to": i.ParentID})
	})
}

type Totals struct {
	Min    int64 `json:"min_minutes"`
	Likely int64 `json:"likely_minutes"`
	Max    int64 `json:"max_minutes"`
}

func (t *Totals) add(i *domain.Estimate) {
	t.Min, t.Likely, t.Max = t.Min+int64(i.Min), t.Likely+int64(i.Likely), t.Max+int64(i.Max)
}

type Progress struct {
	Done            int    `json:"done"`
	Total           int    `json:"total"`
	Percent         int    `json:"percent"`
	Stories         int    `json:"stories"`
	StoriesAccepted int    `json:"stories_accepted"`
	Estimate        Totals `json:"estimate"`
	Remaining       Totals `json:"remaining"`
	NoEstimate      int    `json:"without_estimate"`
}

type TreeItem struct {
	ID       uuid.UUID        `json:"id"`
	Key      string           `json:"key"`
	Title    string           `json:"title"`
	Type     string           `json:"type"`
	Status   string           `json:"status"`
	Depth    int32            `json:"depth"`
	Parent   *uuid.UUID       `json:"parent_id"`
	Closed   bool             `json:"closed"`
	Assignee string           `json:"assignee,omitempty"`
	Estimate *domain.Estimate `json:"estimate,omitempty"`
	Progress *Progress        `json:"progress,omitempty"`
	Version  int64            `json:"version"`
}

type Tree struct {
	Items    []TreeItem `json:"items"`
	Progress Progress   `json:"progress"`
}

func (s *Service) Tree(ctx context.Context, a *Actor, ref string) (Tree, error) {
	i, x, err := s.readable(ctx, a, ref, ReadIssues)
	if err != nil {
		return Tree{}, err
	}
	rows, err := s.q.Descendants(ctx, i.ID)
	if err != nil {
		return Tree{}, translate(err)
	}
	children := map[uuid.UUID][]db.DescendantsRow{}
	for _, r := range rows {
		if r.ParentID != nil && r.ID != i.ID {
			children[*r.ParentID] = append(children[*r.ParentID], r)
		}
	}
	var out Tree
	var walk func(r db.DescendantsRow) Progress
	walk = func(r db.DescendantsRow) Progress {
		item := TreeItem{ID: r.ID, Key: refOf(x.Project.Key, r.Number), Title: r.Title, Type: r.Type, Status: r.Status, Depth: r.Depth, Parent: r.ParentID, Closed: r.ClosedAt != nil, Assignee: r.Assignee, Version: r.Version}
		if r.EstMin != nil {
			item.Estimate = &domain.Estimate{Scope: *r.EstScope, Min: *r.EstMin, Likely: *r.EstLikely, Max: *r.EstMax, Confidence: *r.EstConfidence, Reason: r.EstReason}
		}
		at := len(out.Items)
		out.Items = append(out.Items, item)
		kids := children[r.ID]
		var p Progress
		if len(kids) == 0 && r.Type != domain.TypeEpic && r.Type != domain.TypeStory {
			p.Total = 1
			if item.Closed {
				p.Done = 1
			}
			if item.Estimate == nil || item.Estimate.Scope != "delivery" {
				p.NoEstimate = 1
			} else {
				p.Estimate.add(item.Estimate)
				if !item.Closed {
					p.Remaining.add(item.Estimate)
				}
			}
			return p
		}
		slices.SortFunc(kids, func(a, b db.DescendantsRow) int { return int(a.Number - b.Number) })
		for _, k := range kids {
			c := walk(k)
			p.Done, p.Total, p.NoEstimate = p.Done+c.Done, p.Total+c.Total, p.NoEstimate+c.NoEstimate
			p.Stories, p.StoriesAccepted = p.Stories+c.Stories, p.StoriesAccepted+c.StoriesAccepted
			for _, t := range [][2]*Totals{{&p.Estimate, &c.Estimate}, {&p.Remaining, &c.Remaining}} {
				t[0].Min, t[0].Likely, t[0].Max = t[0].Min+t[1].Min, t[0].Likely+t[1].Likely, t[0].Max+t[1].Max
			}
		}
		if p.Total > 0 {
			p.Percent = p.Done * 100 / p.Total
		}
		own := p
		out.Items[at].Progress = &own
		if r.Type == domain.TypeStory {
			p.Stories++
			if item.Closed && deref(r.Resolution) == "completed" {
				p.StoriesAccepted++
			}
		}
		return p
	}
	for _, r := range rows {
		if r.ID == i.ID {
			out.Progress = walk(r)
		}
	}
	return out, nil
}

type CriterionInput struct {
	Version int64   `json:"version,omitempty"`
	Text    *string `json:"text,omitempty"`
	Result  *string `json:"result,omitempty" jsonschema:"pending, pass or fail"`
	Deleted bool    `json:"deleted,omitempty"`
}

type CriterionRef struct {
	ID        uuid.UUID `json:"id"`
	Text      string    `json:"text"`
	Result    string    `json:"result"`
	Version   int64     `json:"version"`
	ProjectID uuid.UUID `json:"project_id"`
}

func (s *Service) AddCriterion(ctx context.Context, a *Actor, ref, text string) (CriterionRef, error) {
	return run(ctx, s, a, "add_criterion", text, func(tx *Tx) (CriterionRef, error) {
		i, x, err := tx.lock(ctx, ref, EditIssue, -1)
		if err != nil {
			return CriterionRef{}, err
		}
		if i.Type != domain.TypeStory && i.Type != domain.TypeEpic {
			return CriterionRef{}, domain.Invalid("text", "Only stories and epics have acceptance criteria")
		}
		if text = strings.TrimSpace(text); text == "" || len([]rune(text)) > 500 {
			return CriterionRef{}, domain.Invalid("text", "Enter a text up to 500 characters")
		}
		c, err := tx.Queries.AddCriterion(ctx, i.ID, text)
		if err != nil {
			return CriterionRef{}, err
		}
		return CriterionRef{c.ID, c.Text, c.Result, c.Version, x.Project.ID}, tx.record(ctx, i, "criterion", map[string]any{"text": c.Text})
	})
}

func (s *Service) UpdateCriterion(ctx context.Context, a *Actor, id uuid.UUID, in CriterionInput) (CriterionRef, error) {
	return run(ctx, s, a, "update_criterion", in, func(tx *Tx) (CriterionRef, error) {
		c, err := tx.LockCriterion(ctx, id)
		if err != nil {
			return CriterionRef{}, err
		}
		i, x, err := tx.open(ctx, c.IssueID.String(), EditIssue)
		if err != nil {
			return CriterionRef{}, err
		}
		if c.Version != in.Version {
			return CriterionRef{}, stale(in.Version, c.Version)
		}
		if in.Deleted {
			return CriterionRef{ProjectID: x.Project.ID}, tx.DeleteCriterion(ctx, id)
		}
		if in.Text != nil {
			if c.Text = strings.TrimSpace(*in.Text); c.Text == "" || len([]rune(c.Text)) > 500 {
				return CriterionRef{}, domain.Invalid("text", "Enter a text up to 500 characters")
			}
		}
		if in.Result != nil {
			if !domain.In([]string{"pending", "pass", "fail"}, *in.Result) {
				return CriterionRef{}, domain.Invalid("result", "Choose pending, pass or fail")
			}
			c.Result, c.CheckedBy, c.CheckedAt = *in.Result, a.ID(), ptr(s.now())
		}
		if c, err = tx.SaveCriterion(ctx, c.ID, c.Text, c.Result, c.CheckedBy, c.CheckedAt); err != nil {
			return CriterionRef{}, err
		}
		return CriterionRef{c.ID, c.Text, c.Result, c.Version, x.Project.ID}, tx.record(ctx, i, "criterion", map[string]any{"text": c.Text, "result": c.Result})
	})
}

type EpicInput struct {
	Goal     string `json:"goal"`
	Scope    string `json:"scope"`
	DoneWhen string `json:"done_when"`
	StartsOn string `json:"starts_on"`
	EndsOn   string `json:"ends_on"`
}

func (s *Service) SaveEpic(ctx context.Context, a *Actor, ref string, in EpicInput) error {
	_, err := run(ctx, s, a, "save_epic", in, func(tx *Tx) (bool, error) {
		i, _, err := tx.lock(ctx, ref, EditIssue, -1)
		if err != nil {
			return false, err
		}
		if i.Type != domain.TypeEpic {
			return false, domain.Invalid("goal", "Only epics have a goal and a period")
		}
		if len(in.Goal)+len(in.Scope)+len(in.DoneWhen) > bodyLimit {
			return false, domain.ErrTooLarge
		}
		from, err := domain.ParseDate("starts_on", in.StartsOn)
		if err != nil {
			return false, err
		}
		to, err := domain.ParseDate("ends_on", in.EndsOn)
		if err != nil {
			return false, err
		}
		if from != nil && to != nil && to.Before(*from) {
			return false, domain.Invalid("ends_on", "The end comes before the start")
		}
		if err := tx.Queries.SaveEpic(ctx, db.SaveEpicParams{IssueID: i.ID, Goal: in.Goal, Scope: in.Scope, DoneWhen: in.DoneWhen, StartsOn: from, EndsOn: to}); err != nil {
			return false, err
		}
		return true, tx.record(ctx, i, "epic", nil)
	})
	return err
}

// TreeNode is one line of a decomposition plan; Ref names it inside the plan.
type TreeNode struct {
	Ref       string           `json:"ref"`
	Parent    string           `json:"parent" jsonschema:"ref of the parent line or empty"`
	Existing  string           `json:"existing" jsonschema:"key of an issue to reuse or empty"`
	Type      string           `json:"type"`
	Title     string           `json:"title"`
	Body      string           `json:"body"`
	Priority  string           `json:"priority"`
	Criteria  []string         `json:"criteria"`
	BlockedBy []string         `json:"blocked_by" jsonschema:"refs of lines that must finish first"`
	Estimate  *domain.Estimate `json:"estimate"`
}

func (s *Service) ApplyDecomposition(ctx context.Context, a *Actor, ref string, items []TreeNode) ([]IssueRef, error) {
	return run(ctx, s, a, "apply_decomposition", items, func(tx *Tx) ([]IssueRef, error) { return tx.decompose(ctx, ref, items) })
}

// decompose hangs a checked plan under an existing issue.
func (tx *Tx) decompose(ctx context.Context, ref string, items []TreeNode) ([]IssueRef, error) {
	i, x, err := tx.lock(ctx, ref, BatchIssues, -1)
	if err != nil {
		return nil, err
	}
	if err := x.check(EditIssue); err != nil {
		return nil, err
	}
	root := refOf(x.Project.Key, i.Number)
	plan := slices.Clone(items)
	if !slices.ContainsFunc(plan, func(n TreeNode) bool { return n.Existing == root }) {
		plan = append([]TreeNode{{Ref: "root", Existing: root}}, plan...)
	}
	for n := range plan {
		if plan[n].Parent == "" && plan[n].Existing != root {
			plan[n].Parent = plan[0].Ref
		}
	}
	return tx.applyTree(ctx, x, plan)
}

func (tx *Tx) applyTree(ctx context.Context, x Access, items []TreeNode) ([]IssueRef, error) {
	if len(items) < 1 || len(items) > 51 {
		return nil, domain.Invalid("tree", "A plan has from 1 to 50 items")
	}
	if err := tx.serialize(ctx, x.Project.ID, "tree"); err != nil {
		return nil, err
	}
	tx.quiet = true
	made := map[string]db.Issue{}
	var out []IssueRef
	for n, item := range items {
		if item.Ref == "" || made[item.Ref].ID != uuid.Nil {
			return nil, domain.Invalid("tree", "Every line needs its own name")
		}
		parent := ""
		if item.Parent != "" {
			p, ok := made[item.Parent]
			if !ok {
				return nil, domain.Invalid("tree", "Line %d must come after its parent", n+1)
			}
			parent = refOf(x.Project.Key, p.Number)
		}
		var i db.Issue
		var err error
		if item.Existing != "" {
			i, err = tx.reuse(ctx, x, item.Existing, parent)
		} else {
			i, err = tx.createIssue(ctx, x, CreateIssue{Type: item.Type, Title: item.Title, Body: item.Body, Priority: item.Priority, Estimate: item.Estimate, Parent: parent})
			for _, c := range item.Criteria {
				if err == nil && (item.Type == domain.TypeStory || item.Type == domain.TypeEpic) && strings.TrimSpace(c) != "" {
					_, err = tx.Queries.AddCriterion(ctx, i.ID, domain.Shorten(c, 500))
				}
			}
		}
		if err != nil {
			e := *domain.AsError(err)
			if e.Status >= 500 {
				return nil, err
			}
			e.Details = map[string]any{"line": n + 1, "ref": item.Ref}
			return nil, &e
		}
		made[item.Ref] = i
		out = append(out, tx.s.issueRef(x.Project, i))
	}
	for _, item := range items {
		for _, b := range item.BlockedBy {
			blocker, ok := made[b]
			if !ok {
				return nil, domain.Invalid("tree", "Unknown blocker %s", b)
			}
			if _, err := tx.link(ctx, blocker, made[item.Ref], LinkInput{Kind: "blocks"}); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (tx *Tx) reuse(ctx context.Context, x Access, key, parent string) (db.Issue, error) {
	i, err := tx.s.issueByRef(ctx, tx.Queries, key)
	if err != nil || i.ProjectID != x.Project.ID || i.HiddenAt != nil {
		return i, domain.Invalid("existing", "Choose an issue of this project")
	}
	if i, err = tx.LockIssue(ctx, i.ID); err != nil || parent == "" {
		return i, err
	}
	p, err := tx.parent(ctx, x.Project, parent)
	if err != nil {
		return i, err
	}
	if same(i.ParentID, &p.ID) {
		return i, nil
	}
	i.ParentID = &p.ID
	if err := tx.checkTree(ctx, i); err != nil {
		return i, err
	}
	if i, err = tx.save(ctx, i); err != nil {
		return i, err
	}
	return i, tx.record(ctx, i, "parent", map[string]any{"to": p.ID})
}

type ReleaseInput struct {
	Version     int64   `json:"version,omitempty"`
	Name        *string `json:"name,omitempty"`
	Goal        *string `json:"goal,omitempty"`
	Description *string `json:"description,omitempty"`
	Notes       *string `json:"notes,omitempty"`
	PlannedOn   *string `json:"planned_on,omitempty"`
	State       *string `json:"state,omitempty" jsonschema:"planned, active or cancelled"`
}

func (in ReleaseInput) apply(r *db.Release) (err error) {
	set(&r.Goal, in.Goal)
	set(&r.Description, in.Description)
	set(&r.Notes, in.Notes)
	if in.Name != nil {
		if r.Name = strings.TrimSpace(*in.Name); r.Name == "" || len([]rune(r.Name)) > 100 {
			return domain.Invalid("name", "Enter a name up to 100 characters")
		}
	}
	if len(r.Goal)+len(r.Description) > bodyLimit || len(r.Notes) > bodyLimit {
		return domain.ErrTooLarge
	}
	if in.PlannedOn != nil {
		if r.PlannedOn, err = domain.ParseDate("planned_on", *in.PlannedOn); err != nil {
			return err
		}
	}
	if in.State != nil && *in.State != r.State {
		if r.State == "released" || !domain.In([]string{"planned", "active", "cancelled"}, *in.State) {
			return domain.Invalid("state", "Choose a state from the list")
		}
		r.State = *in.State
	}
	return nil
}

func (s *Service) CreateRelease(ctx context.Context, a *Actor, key string, in ReleaseInput) (db.Release, error) {
	return run(ctx, s, a, "create_release", in, func(tx *Tx) (db.Release, error) {
		x, err := s.lockedProject(ctx, tx, key, ManageReleases, -1)
		if err != nil {
			return db.Release{}, err
		}
		var r db.Release
		if in.Name == nil {
			in.Name = new(string)
		}
		in.State = nil
		if err := in.apply(&r); err != nil {
			return r, err
		}
		if r, err = tx.Queries.CreateRelease(ctx, x.Project.ID, r.Name, r.Goal, r.Description, r.PlannedOn); err != nil {
			return r, err
		}
		return r, tx.projectEvent(ctx, "project", x.Project)
	})
}

func (tx *Tx) saveRelease(ctx context.Context, r db.Release) (db.Release, error) {
	return tx.SaveRelease(ctx, db.SaveReleaseParams{ID: r.ID, Version: r.Version, Name: r.Name, Goal: r.Goal, Description: r.Description, Notes: r.Notes, PlannedOn: r.PlannedOn, State: r.State, ReleasedAt: r.ReleasedAt})
}

func (tx *Tx) lockRelease(ctx context.Context, id uuid.UUID, version int64) (db.Release, Access, error) {
	r, err := tx.LockRelease(ctx, id)
	if err != nil {
		return r, Access{}, err
	}
	x, err := tx.require(ctx, r.ProjectID, ManageReleases)
	if err != nil {
		return r, x, err
	}
	if r.Version != version {
		return r, x, stale(version, r.Version)
	}
	return r, x, nil
}

func (s *Service) UpdateRelease(ctx context.Context, a *Actor, id uuid.UUID, in ReleaseInput) (db.Release, error) {
	return run(ctx, s, a, "update_release", in, func(tx *Tx) (db.Release, error) {
		r, x, err := tx.lockRelease(ctx, id, in.Version)
		if err != nil {
			return r, err
		}
		if err := in.apply(&r); err != nil {
			return r, err
		}
		if r, err = tx.saveRelease(ctx, r); err != nil {
			return r, err
		}
		if r.State == "released" {
			if err := tx.audit(ctx, "release.edit", r.Name, &r.ProjectID, nil); err != nil {
				return r, err
			}
		}
		return r, tx.projectEvent(ctx, "project", x.Project)
	})
}

type PublishRelease struct {
	Version int64      `json:"version"`
	Notes   string     `json:"notes"`
	MoveTo  *uuid.UUID `json:"move_to,omitempty" jsonschema:"release for unfinished issues, empty to clear"`
	Clear   bool       `json:"clear,omitempty"`
}

func (s *Service) PublishRelease(ctx context.Context, a *Actor, id uuid.UUID, in PublishRelease) (db.Release, error) {
	return run(ctx, s, a, "publish_release", in, func(tx *Tx) (db.Release, error) {
		r, x, err := tx.lockRelease(ctx, id, in.Version)
		if err != nil {
			return r, err
		}
		if r.State == "released" || r.State == "cancelled" {
			return r, domain.Conflict("released", "This release is already finished")
		}
		issues, err := tx.ReleaseIssues(ctx, &r.ID)
		if err != nil {
			return r, err
		}
		open := 0
		for _, i := range issues {
			if i.ClosedAt == nil {
				open++
			}
		}
		if open > 0 && in.MoveTo == nil && !in.Clear {
			return r, domain.ErrConfirm.WithMessage("%d issues are not done. Move them before you publish", open).With(map[string]any{"reason": "unfinished"})
		}
		if in.MoveTo != nil {
			to, err := tx.GetRelease(ctx, *in.MoveTo)
			if err != nil || to.ProjectID != r.ProjectID || to.ID == r.ID || to.State == "released" {
				return r, domain.Invalid("move_to", "Choose a release of this project")
			}
		}
		if err := tx.SnapshotRelease(ctx, &r.ID); err != nil {
			return r, err
		}
		if _, err := tx.MoveReleaseIssues(ctx, &r.ID, in.MoveTo); err != nil {
			return r, err
		}
		if len(in.Notes) > bodyLimit {
			return r, domain.ErrTooLarge
		}
		r.Notes, r.State, r.ReleasedAt = in.Notes, "released", ptr(s.now())
		if r, err = tx.saveRelease(ctx, r); err != nil {
			return r, err
		}
		if err := tx.audit(ctx, "release.publish", r.Name, &r.ProjectID, map[string]any{"moved": open}); err != nil {
			return r, err
		}
		return r, tx.projectEvent(ctx, "project", x.Project)
	})
}

type ReleaseView struct {
	db.Release
	Total int64    `json:"total"`
	Done  int64    `json:"done"`
	Open  int64    `json:"open_blockers"`
	Cards []Card   `json:"issues,omitempty"`
	Draft string   `json:"draft_notes,omitempty"`
	Items []string `json:"released_items,omitempty"`
}

func (r ReleaseView) Percent() int {
	if r.Total == 0 {
		return 0
	}
	return int(r.Done * 100 / r.Total)
}

func (s *Service) Releases(ctx context.Context, a *Actor, key string) ([]ReleaseView, error) {
	x, err := s.Allowed(ctx, a, key, ReadIssues)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListReleases(ctx, x.Project.ID)
	if err != nil {
		return nil, translate(err)
	}
	out := make([]ReleaseView, len(rows))
	for n, r := range rows {
		out[n] = ReleaseView{Release: db.Release{ID: r.ID, ProjectID: r.ProjectID, Name: r.Name, Goal: r.Goal, Description: r.Description, Notes: r.Notes, PlannedOn: r.PlannedOn, ReleasedAt: r.ReleasedAt, State: r.State, Position: r.Position, Version: r.Version, CreatedAt: r.CreatedAt}, Total: r.Total, Done: r.Done}
	}
	return out, nil
}

func (s *Service) Release(ctx context.Context, a *Actor, id uuid.UUID) (ReleaseView, Access, error) {
	r, err := s.q.GetRelease(ctx, id)
	if err != nil {
		return ReleaseView{}, Access{}, translate(err)
	}
	p, err := s.q.GetProject(ctx, r.ProjectID)
	if err != nil {
		return ReleaseView{}, Access{}, translate(err)
	}
	all, err := s.Releases(ctx, a, p.Key)
	if err != nil {
		return ReleaseView{}, Access{}, err
	}
	x, err := s.projectAccess(ctx, a, p)
	if err != nil {
		return ReleaseView{}, x, err
	}
	for _, v := range all {
		if v.ID != id {
			continue
		}
		page, err := s.Issues(ctx, a, Filter{Projects: []string{p.Key}, Release: id.String(), State: "all", Limit: 100})
		if err != nil {
			return v, x, err
		}
		v.Cards = page.Items
		for _, c := range v.Cards {
			v.Open += int64(min(1, len(c.Blockers)))
		}
		if v.State == "released" {
			items, err := s.q.ReleaseItems(ctx, id)
			if err != nil {
				return v, x, translate(err)
			}
			for _, i := range items {
				if i.HiddenAt == nil {
					v.Items = append(v.Items, refOf(i.Key, i.Number)+" "+i.Title)
				}
			}
		}
		v.Draft = draftNotes(v.Cards)
		return v, x, nil
	}
	return ReleaseView{}, x, domain.ErrNotFound
}

func draftNotes(cards []Card) string {
	var b strings.Builder
	for _, g := range []struct {
		title string
		types []string
	}{{"New", []string{"feature", "story"}}, {"Improved", []string{"improvement"}}, {"Fixed", []string{"bug"}}, {"Other", []string{"task", "subtask"}}} {
		first := true
		for _, c := range cards {
			if c.ClosedAt == nil || !domain.In(g.types, c.Type) || domain.In([]string{"duplicate", "declined", "cannot_reproduce"}, deref(c.Resolution)) {
				continue
			}
			if first {
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString("## " + g.title + "\n\n")
				first = false
			}
			fmt.Fprintf(&b, "- %s (%s)\n", c.Title, c.Key())
		}
	}
	return b.String()
}

func (tx *Tx) checkRelease(ctx context.Context, i db.Issue, to *uuid.UUID) error {
	for _, id := range []*uuid.UUID{i.ReleaseID, to} {
		if id == nil {
			continue
		}
		r, err := tx.GetRelease(ctx, *id)
		if err != nil || r.ProjectID != i.ProjectID {
			return domain.Invalid("release_id", "Choose a release of this project")
		}
		if r.State == "released" && id == to {
			return domain.Conflict("released", "This release is already finished")
		}
	}
	return nil
}

type SavedView struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Project string    `json:"project,omitempty"`
	Query   string    `json:"query"`
}

func (s *Service) SaveView(ctx context.Context, a *Actor, name, project, query string) (SavedView, error) {
	return run(ctx, s, a, "save_view", []any{name, project, query}, func(tx *Tx) (SavedView, error) {
		if err := a.personal(ScopePlanWrite); err != nil {
			return SavedView{}, err
		}
		if name = strings.TrimSpace(name); name == "" || len([]rune(name)) > 100 || len(query) > 2000 {
			return SavedView{}, domain.Invalid("name", "Enter a name up to 100 characters")
		}
		f := ParseFilter(query)
		var id *uuid.UUID
		if project != "" {
			p, err := tx.GetProjectByKey(ctx, strings.ToUpper(project))
			if err != nil {
				return SavedView{}, err
			}
			if _, err := tx.require(ctx, p.ID, Configure); err != nil {
				return SavedView{}, err
			}
			f.Projects, id = []string{p.Key}, &p.ID
		}
		v, err := tx.AddView(ctx, a.User.ID, id, name, f.Encode())
		return SavedView{v.ID, v.Name, project, v.Query}, err
	})
}

func (s *Service) Views(ctx context.Context, a *Actor) ([]SavedView, error) {
	rows, err := s.q.ListViews(ctx, a.ID(), a.reach(ScopeIssuesRead))
	out := make([]SavedView, 0, len(rows))
	for _, v := range rows {
		out = append(out, SavedView{v.ID, v.Name, v.ProjectKey, v.Query})
	}
	return out, translate(err)
}

func (s *Service) DeleteView(ctx context.Context, a *Actor, id uuid.UUID) error {
	_, err := run(ctx, s, a, "delete_view", id, func(tx *Tx) (bool, error) {
		v, err := tx.GetView(ctx, id)
		if err != nil {
			return false, err
		}
		if v.ProjectID != nil {
			if _, err := tx.require(ctx, *v.ProjectID, Configure); err != nil {
				return false, err
			}
		} else if v.OwnerID != a.User.ID {
			return false, domain.ErrNotFound
		}
		return true, tx.Queries.DeleteView(ctx, id)
	})
	return err
}

// Roadmap groups open and finished work by release.
type Roadmap struct {
	Releases  []ReleaseView `json:"releases"`
	Unplanned []Card        `json:"unplanned"`
}

func (s *Service) Roadmap(ctx context.Context, a *Actor, key string) (Roadmap, error) {
	var out Roadmap
	rel, err := s.Releases(ctx, a, key)
	if err != nil {
		return out, err
	}
	page, err := s.Issues(ctx, a, Filter{Projects: []string{key}, State: "all", Sort: "priority", Limit: 500, internal: true})
	if err != nil {
		return out, err
	}
	at := map[uuid.UUID]int{}
	for n, r := range rel {
		at[r.ID] = n
	}
	for _, c := range page.Items {
		if c.ReleaseID == nil {
			if c.ClosedAt == nil && (c.Type == domain.TypeEpic || c.ParentID == nil) {
				out.Unplanned = append(out.Unplanned, c)
			}
		} else if n, ok := at[*c.ReleaseID]; ok {
			rel[n].Cards = append(rel[n].Cards, c)
		}
	}
	out.Releases = rel
	return out, nil
}
