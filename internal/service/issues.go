package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

const (
	bodyLimit    = 64 << 10
	commentLimit = 16 << 10
	rankStep     = int64(1 << 20)
)

// issueByRef finds an issue by key or UUID and never tells hidden from missing.
func (s *Service) issueByRef(ctx context.Context, q *db.Queries, ref string) (db.Issue, error) {
	if id, err := uuid.Parse(ref); err == nil {
		i, err := q.GetIssue(ctx, id)
		return i, translate(err)
	}
	r, ok := domain.ParseRef(ref, s.opt.BaseURL)
	if !ok || r.Project == "" {
		return db.Issue{}, domain.ErrNotFound
	}
	i, err := q.GetIssueByRef(ctx, r.Project, r.Number)
	return i, translate(err)
}

// readable loads an issue outside a transaction for pages and lists.
func (s *Service) readable(ctx context.Context, a *Actor, ref string, p Perm) (db.Issue, Access, error) {
	i, err := s.issueByRef(ctx, s.q, ref)
	if err != nil {
		return i, Access{}, err
	}
	project, err := s.q.GetProject(ctx, i.ProjectID)
	if err != nil {
		return i, Access{}, translate(err)
	}
	x, err := s.projectAccess(ctx, a, project)
	if err != nil {
		return i, x, err
	}
	if i.HiddenAt != nil && x.Role < domain.RoleMaintainer {
		return i, x, domain.ErrNotFound
	}
	return i, x, x.check(p)
}

// open loads an issue and its access inside a transaction without locking the issue.
func (tx *Tx) open(ctx context.Context, ref string, p Perm) (db.Issue, Access, error) {
	i, err := tx.s.issueByRef(ctx, tx.Queries, ref)
	if err != nil {
		return i, Access{}, err
	}
	x, err := tx.access(ctx, i.ProjectID)
	if err != nil {
		return i, x, err
	}
	if i.HiddenAt != nil && x.Role < domain.RoleMaintainer {
		return i, x, domain.ErrNotFound
	}
	return i, x, x.check(p)
}

// lock loads an issue for update and checks the version the caller saw.
func (tx *Tx) lock(ctx context.Context, ref string, p Perm, version int64) (db.Issue, Access, error) {
	i, x, err := tx.open(ctx, ref, p)
	if err != nil {
		return i, x, err
	}
	if i, err = tx.LockIssue(ctx, i.ID); err != nil {
		return i, x, err
	}
	if i.HiddenAt != nil && p != Triage {
		return i, x, domain.Conflict("hidden", "This issue is hidden by moderation")
	}
	if version >= 0 && i.Version != version {
		return i, x, stale(version, i.Version)
	}
	return i, x, nil
}

func (tx *Tx) save(ctx context.Context, i db.Issue) (db.Issue, error) {
	saved, err := tx.SaveIssue(ctx, db.SaveIssueParams{
		ID: i.ID, Version: i.Version, Type: i.Type, TypeGuess: i.TypeGuess, Title: i.Title, Body: i.Body, Intake: i.Intake, NeedsReply: i.NeedsReply, RepliedAt: i.RepliedAt, Risk: i.Risk,
		StatusID: i.StatusID, Resolution: i.Resolution, ResolutionNote: i.ResolutionNote, DuplicateOf: i.DuplicateOf, Priority: i.Priority, Severity: i.Severity,
		EstScope: i.EstScope, EstMin: i.EstMin, EstLikely: i.EstLikely, EstMax: i.EstMax, EstConfidence: i.EstConfidence, EstReason: i.EstReason, AssigneeID: i.AssigneeID, DueOn: i.DueOn, Rank: i.Rank,
		ParentID: i.ParentID, ReleaseID: i.ReleaseID, AnalysisState: i.AnalysisState, HiddenAt: i.HiddenAt, ClosedAt: i.ClosedAt, SourceText: i.SourceText, Report: i.Report,
	})
	if missing(err) {
		return i, domain.ErrStale
	}
	return saved, err
}

// record writes one history entry and one outbox event for a change.
func (tx *Tx) record(ctx context.Context, i db.Issue, kind string, data map[string]any) error {
	if data == nil {
		data = map[string]any{}
	}
	a := tx.actor
	if err := tx.AddActivity(ctx, db.AddActivityParams{IssueID: &i.ID, ProjectID: &i.ProjectID, ActorID: a.ID(), Source: a.Source, Client: a.Client, Kind: kind, Data: raw(data)}); err != nil {
		return err
	}
	if a.Source != domain.SourceCodex && domain.In(learnFrom, kind) {
		if err := tx.LearnSoon(ctx, i.ProjectID, tx.s.now().Add(learnDelay)); err != nil {
			return err
		}
	}
	data["change"], data["source"], data["client"] = kind, a.Source, a.Client
	_, err := tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "issue", ProjectID: &i.ProjectID, IssueID: &i.ID, ActorID: a.ID(), Version: i.Version, Data: raw(data)})
	return err
}

// notify addresses people directly instead of the followers of an issue.
func (tx *Tx) notify(ctx context.Context, kind string, users []uuid.UUID, i *db.Issue, data map[string]any) error {
	if data == nil {
		data = map[string]any{}
	}
	data["change"], data["users"] = kind, users
	arg := db.AddOutboxParams{Kind: "direct", ActorID: tx.actor.ID(), Data: raw(data)}
	if i != nil {
		arg.IssueID, arg.ProjectID, arg.Version = &i.ID, &i.ProjectID, i.Version
	}
	_, err := tx.AddOutbox(ctx, arg)
	return err
}

func (a *Actor) fieldSource() string {
	switch a.Source {
	case domain.SourceAPI, domain.SourceMCP, domain.SourceCodex:
		return a.Source
	}
	return domain.SourceHuman
}

// mark remembers who set a field; every deliberate edit protects it from Codex.
func (tx *Tx) mark(ctx context.Context, i db.Issue, field, reason, previous string) error {
	src := tx.actor.fieldSource()
	return tx.SetProvenance(ctx, db.SetProvenanceParams{IssueID: i.ID, Field: field, Source: src, Locked: src != domain.SourceCodex, Reason: reason, Previous: previous, UserID: tx.actor.ID()})
}

type CreateIssue struct {
	Type      string           `json:"type,omitempty" jsonschema:"task, bug, feature, improvement, epic, story or subtask"`
	Title     string           `json:"title"`
	Body      string           `json:"body,omitempty" jsonschema:"Markdown"`
	StatusID  *uuid.UUID       `json:"status_id,omitempty"`
	Group     string           `json:"group,omitempty" jsonschema:"backlog, todo, in_progress, review, testing or done"`
	Assignee  string           `json:"assignee,omitempty" jsonschema:"login of a project member or - for nobody"`
	Priority  string           `json:"priority,omitempty" jsonschema:"urgent, high, normal, low or none"`
	Reason    string           `json:"priority_reason,omitempty"`
	Severity  string           `json:"severity,omitempty"`
	Estimate  *domain.Estimate `json:"estimate,omitempty"`
	Labels    []uuid.UUID      `json:"labels,omitempty"`
	DueOn     string           `json:"due_on,omitempty"`
	Parent    string           `json:"parent,omitempty" jsonschema:"key of the parent issue"`
	ReleaseID *uuid.UUID       `json:"release_id,omitempty"`
	Checklist []string         `json:"checklist,omitempty"`
	Files     []uuid.UUID      `json:"files,omitempty"`
	Decisions []uuid.UUID      `json:"decisions,omitempty" jsonschema:"ids of memory entries that shaped this issue"`
}

type IssueRef struct {
	ID        uuid.UUID `json:"id"`
	Key       string    `json:"key"`
	URL       string    `json:"url"`
	Version   int64     `json:"version"`
	ProjectID uuid.UUID `json:"project_id"`
}

func (s *Service) issueRef(p db.Project, i db.Issue) IssueRef {
	key := domain.Ref{Project: p.Key, Number: i.Number}.String()
	return IssueRef{ID: i.ID, Key: key, URL: s.opt.BaseURL + "/i/" + key, Version: i.Version, ProjectID: p.ID}
}

func (s *Service) CreateIssue(ctx context.Context, a *Actor, key string, in CreateIssue) (IssueRef, error) {
	return run(ctx, s, a, "create_issue", in, func(tx *Tx) (IssueRef, error) {
		p, err := tx.GetProjectByKey(ctx, key)
		if err != nil {
			return IssueRef{}, err
		}
		x, err := tx.require(ctx, p.ID, EditIssue)
		if err != nil {
			return IssueRef{}, err
		}
		i, err := tx.createIssue(ctx, x, in)
		return s.issueRef(x.Project, i), err
	})
}

func (tx *Tx) createIssue(ctx context.Context, x Access, in CreateIssue) (db.Issue, error) {
	var none db.Issue
	a := tx.actor
	title, err := domain.Title("title", in.Title)
	if err != nil {
		return none, err
	}
	body, err := domain.Text("body", in.Body, bodyLimit)
	if err != nil {
		return none, err
	}
	if in.Type == "" {
		in.Type = domain.TypeTask
	}
	if !domain.In(domain.Types, in.Type) {
		return none, domain.Invalid("type", "Choose a type from the list")
	}
	arg := db.CreateIssueParams{ProjectID: x.Project.ID, Type: in.Type, Title: title, Body: body, SourceText: body, Intake: domain.IntakeAccepted, Priority: "none", AuthorID: a.User.ID, Channel: a.channel(), AnalysisState: "skipped"}
	if in.Priority != "" && in.Priority != "none" {
		if err := x.check(PrioritizeIssue); err != nil {
			return none, err
		}
		if !domain.In(domain.Priorities, in.Priority) {
			return none, domain.Invalid("priority", "Choose a priority from the list")
		}
		arg.Priority = in.Priority
	}
	if in.Severity != "" {
		if in.Type != domain.TypeBug || !domain.In(domain.Severities, in.Severity) {
			return none, domain.Invalid("severity", "Only bugs have a severity")
		}
		arg.Severity = &in.Severity
	}
	if arg.DueOn, err = domain.ParseDate("due_on", in.DueOn); err != nil {
		return none, err
	}
	if arg.AssigneeID, err = tx.initialAssignee(ctx, x.Project, in.Assignee); err != nil {
		return none, err
	}
	st, err := tx.status(ctx, x.Project.ID, in.StatusID, in.Group, domain.GroupBacklog)
	if err != nil {
		return none, err
	}
	if _, err := tx.LockStatuses(ctx, []uuid.UUID{st.ID}); err != nil {
		return none, err
	}
	if err := tx.checkLimit(ctx, st, 1, false); err != nil {
		return none, err
	}
	if in.Parent != "" {
		parent, err := tx.parent(ctx, x.Project, in.Parent)
		if err != nil {
			return none, err
		}
		arg.ParentID = &parent.ID
	}
	if in.Type == domain.TypeSubtask && arg.ParentID == nil {
		return none, domain.Invalid("parent", "A subtask needs a parent issue")
	}
	if in.ReleaseID != nil {
		r, err := tx.GetRelease(ctx, *in.ReleaseID)
		if err != nil || r.ProjectID != x.Project.ID || r.State == "released" {
			return none, domain.Invalid("release_id", "Choose a release of this project")
		}
		arg.ReleaseID = in.ReleaseID
	}
	if arg.Number, err = tx.NextNumber(ctx, x.Project.ID); err != nil {
		return none, err
	}
	last, err := tx.MaxRank(ctx, &st.ID)
	if err != nil {
		return none, err
	}
	arg.StatusID, arg.Rank = &st.ID, last+rankStep
	i, err := tx.Queries.CreateIssue(ctx, arg)
	if err != nil {
		return i, err
	}
	if i.ParentID != nil {
		if err := tx.checkTree(ctx, i); err != nil {
			return i, err
		}
	}
	if in.Estimate != nil {
		if err := x.check(EstimateIssue); err != nil {
			return i, err
		}
		if err := in.Estimate.Validate(); err != nil {
			return i, err
		}
		setEstimate(&i, in.Estimate)
		if err := tx.mark(ctx, i, "estimate", in.Estimate.Reason, ""); err != nil {
			return i, err
		}
	}
	if arg.Priority != "none" {
		if err := tx.mark(ctx, i, "priority", in.Reason, ""); err != nil {
			return i, err
		}
	}
	for _, field := range []string{"type", "title"} {
		if err := tx.mark(ctx, i, field, "", ""); err != nil {
			return i, err
		}
	}
	if err := tx.setLabels(ctx, i, in.Labels); err != nil {
		return i, err
	}
	if len(in.Decisions) > 0 {
		if err := x.check(ReadMemory); err != nil {
			return i, err
		}
		if err := tx.UseMemories(ctx, i.ID, in.Decisions); err != nil {
			return i, err
		}
	}
	for n, text := range in.Checklist {
		if n >= 100 {
			return i, domain.Invalid("checklist", "A checklist can have up to 100 items")
		}
		if _, err := tx.addItem(ctx, i, text, rankStep*int64(n+1), nil); err != nil {
			return i, err
		}
	}
	if err := tx.attach(ctx, in.Files, &i.ID, nil, nil); err != nil {
		return i, err
	}
	if st.Grp == domain.GroupDone {
		i.ClosedAt, i.Resolution = ptr(tx.s.now()), ptr(defaultResolution(i.Type))
	}
	if i.AnalysisState, err = tx.queueAnalysis(ctx, i, false); err != nil {
		return i, err
	}
	if i, err = tx.save(ctx, i); err != nil {
		return i, err
	}
	if err := tx.follow(ctx, i); err != nil {
		return i, err
	}
	mentioned, err := tx.syncRefs(ctx, x, i, nil, i.Title+"\n"+i.Body)
	if err != nil {
		return i, err
	}
	return i, tx.record(ctx, i, "created", map[string]any{"mentioned": mentioned, "assignee": i.AssigneeID})
}

func (a *Actor) channel() string {
	if a.Source == domain.SourceHuman {
		return "web"
	}
	return a.Source
}

func defaultResolution(typ string) string {
	if typ == domain.TypeBug {
		return "fixed"
	}
	return "completed"
}

func (tx *Tx) follow(ctx context.Context, i db.Issue) error {
	for _, u := range []*uuid.UUID{&i.AuthorID, i.AssigneeID} {
		if u != nil {
			if err := tx.Subscribe(ctx, *u, i.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// An explicit "-" opts out at creation. Clearing a saved assignment never reapplies a default.
func (tx *Tx) initialAssignee(ctx context.Context, p db.Project, login string) (*uuid.UUID, error) {
	if login == "-" {
		return nil, nil
	}
	if login != "" {
		return tx.assignee(ctx, p, login)
	}
	return tx.memberID(ctx, p, tx.s.DefaultAssignee(), true)
}

func (tx *Tx) assignee(ctx context.Context, p db.Project, login string) (*uuid.UUID, error) {
	return tx.memberID(ctx, p, login, false)
}

func (tx *Tx) memberID(ctx context.Context, p db.Project, login string, optional bool) (*uuid.UUID, error) {
	if login == "" {
		return nil, nil
	}
	u, err := tx.GetUserByLogin(ctx, login)
	if err != nil && !missing(err) {
		return nil, err
	}
	if optional && missing(err) {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Invalid("assignee", "Choose a member of this project")
	}
	facts, err := tx.AccessFacts(ctx, p.ID, u.ID)
	if err != nil {
		return nil, err
	}
	if facts.Banned || (u.ID != p.OwnerID && domain.ParseRole(facts.Role) < domain.RoleMember) {
		if optional {
			return nil, nil
		}
		return nil, domain.Invalid("assignee", "Choose a member of this project")
	}
	return &u.ID, nil
}

// status picks an exact column or the default column of a group.
func (tx *Tx) status(ctx context.Context, project uuid.UUID, id *uuid.UUID, group, fallback string) (db.ProjectStatus, error) {
	if id != nil {
		st, err := tx.GetStatus(ctx, *id)
		if err != nil || st.ProjectID != project {
			return st, domain.Invalid("status_id", "Choose a column of this project")
		}
		return st, nil
	}
	if group == "" {
		group = fallback
	}
	st, err := tx.DefaultStatus(ctx, project, group)
	if err != nil {
		return st, domain.Invalid("group", "Choose a group from the list")
	}
	return st, nil
}

func (tx *Tx) checkLimit(ctx context.Context, st db.ProjectStatus, adding int64, confirmed bool) error {
	if st.WipLimit == nil || st.WipMode == "off" {
		return nil
	}
	n, err := tx.CountInStatus(ctx, &st.ID)
	if err != nil || n+adding <= int64(*st.WipLimit) {
		return err
	}
	details := map[string]any{"limit": *st.WipLimit, "current": n, "column": st.Name}
	if st.WipMode == "warn" {
		if confirmed {
			return nil
		}
		return domain.ErrConfirm.WithMessage("%s already has %d issues out of %d", st.Name, n, *st.WipLimit).With(details)
	}
	return domain.ErrWIP.WithMessage(domain.ErrWIP.Message, n, *st.WipLimit).With(details)
}

func (tx *Tx) setLabels(ctx context.Context, i db.Issue, labels []uuid.UUID) error {
	if labels == nil {
		return nil
	}
	if len(labels) > 20 {
		return domain.Invalid("labels", "An issue can have up to 20 labels")
	}
	if err := tx.ClearLabels(ctx, i.ID); err != nil {
		return err
	}
	for _, l := range labels {
		if err := tx.AddLabel(ctx, i.ProjectID, i.ID, l); err != nil {
			return domain.Invalid("labels", "Choose labels of this project")
		}
	}
	return nil
}

// syncRefs stores links found in text and returns mentioned people who can read the issue.
func (tx *Tx) syncRefs(ctx context.Context, x Access, i db.Issue, comment *uuid.UUID, text string) ([]uuid.UUID, error) {
	clear := func() error { return tx.ClearIssueMentions(ctx, i.ID) }
	if comment != nil {
		clear = func() error { return tx.ClearCommentMentions(ctx, comment) }
	}
	if err := clear(); err != nil {
		return nil, err
	}
	var refs, keys []string
	for _, r := range domain.FindRefs(text) {
		refs, keys = append(refs, r.String()), append(keys, r.Project)
	}
	if len(refs) > 0 {
		found, err := tx.ResolveRefs(ctx, tx.actor.ID(), tx.actor.reach(ScopeIssuesRead), refs, keys)
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			if f.ID != i.ID {
				if err := tx.AddMention(ctx, i.ID, comment, f.ID); err != nil {
					return nil, err
				}
			}
		}
	}
	var people []uuid.UUID
	for _, login := range domain.FindMentions(text) {
		u, err := tx.GetUserByLogin(ctx, login)
		if err != nil {
			continue
		}
		role, err := tx.ProjectRole(ctx, x.Project.ID, u.ID)
		if err != nil {
			return nil, err
		}
		if (role != "" || x.Project.Visibility == "public") && !slices.Contains(people, u.ID) {
			people = append(people, u.ID)
			if err := tx.Subscribe(ctx, u.ID, i.ID); err != nil {
				return nil, err
			}
		}
	}
	return people, nil
}

type UpdateIssue struct {
	Version  int64                 `json:"version"`
	Title    *string               `json:"title,omitempty"`
	Body     *string               `json:"body,omitempty"`
	Type     *string               `json:"type,omitempty"`
	Severity domain.Opt[string]    `json:"severity,omitzero"`
	Assignee domain.Opt[string]    `json:"assignee,omitzero"`
	DueOn    domain.Opt[string]    `json:"due_on,omitzero"`
	Labels   *[]uuid.UUID          `json:"labels,omitempty"`
	Release  domain.Opt[uuid.UUID] `json:"release_id,omitzero"`
	Report   map[string]string     `json:"report,omitempty"`
	Files    []uuid.UUID           `json:"files,omitempty"`
}

func (s *Service) UpdateIssue(ctx context.Context, a *Actor, ref string, in UpdateIssue) (IssueRef, error) {
	return run(ctx, s, a, "update_issue", in, func(tx *Tx) (IssueRef, error) {
		i, x, err := tx.lock(ctx, ref, EditOwn, in.Version)
		if err != nil {
			return IssueRef{}, err
		}
		if x.Role < domain.RoleMember && !in.ownReport(a, i) {
			return IssueRef{}, domain.ErrForbidden
		}
		i, err = tx.updateIssue(ctx, x, i, in)
		return s.issueRef(x.Project, i), err
	})
}

// ownReport lets authors fix the text of a report until the team decides on it.
func (in UpdateIssue) ownReport(a *Actor, i db.Issue) bool {
	return i.AuthorID == a.User.ID && i.Intake == domain.IntakePending && !in.Severity.Set && !in.Assignee.Set && !in.DueOn.Set && in.Labels == nil && !in.Release.Set
}

func (tx *Tx) updateIssue(ctx context.Context, x Access, i db.Issue, in UpdateIssue) (db.Issue, error) {
	changes := map[string]any{}
	was := i
	change := func(field string, from, to any) { changes[field] = []any{from, to} }
	if in.Title != nil {
		title, err := domain.Title("title", *in.Title)
		if err != nil {
			return i, err
		}
		if title != i.Title {
			change("title", i.Title, title)
			i.Title = title
		}
	}
	if in.Body != nil {
		body, err := domain.Text("body", *in.Body, bodyLimit)
		if err != nil {
			return i, err
		}
		if body != i.Body {
			changes["body"] = true
			i.Body = body
		}
	}
	if changes["title"] != nil || changes["body"] != nil {
		if err := tx.AddRevision(ctx, &i.ID, nil, tx.actor.ID(), was.Title, was.Body); err != nil {
			return i, err
		}
	}
	if in.Type != nil && *in.Type != i.Type {
		if !domain.In(domain.Types, *in.Type) || (x.Role < domain.RoleMember && !domain.In(domain.WorkTypes, *in.Type)) {
			return i, domain.Invalid("type", "Choose a type from the list")
		}
		change("type", i.Type, *in.Type)
		i.Type, i.TypeGuess = *in.Type, false
		if i.Type != domain.TypeBug {
			i.Severity = nil
		}
	}
	if in.Severity.Set {
		if v := in.Severity.Value; v != nil && *v != "" {
			if i.Type != domain.TypeBug || !domain.In(domain.Severities, *v) {
				return i, domain.Invalid("severity", "Only bugs have a severity")
			}
		} else {
			in.Severity.Value = nil
		}
		if !same(i.Severity, in.Severity.Value) {
			change("severity", i.Severity, in.Severity.Value)
			i.Severity = in.Severity.Value
		}
	}
	if in.Assignee.Set {
		if err := x.check(MoveIssue); err != nil {
			return i, err
		}
		to, err := tx.assignee(ctx, x.Project, deref(in.Assignee.Value))
		if err != nil {
			return i, err
		}
		if !same(i.AssigneeID, to) {
			change("assignee", i.AssigneeID, to)
			i.AssigneeID = to
		}
	}
	if in.DueOn.Set {
		due, err := domain.ParseDate("due_on", deref(in.DueOn.Value))
		if err != nil {
			return i, err
		}
		if (due == nil) != (i.DueOn == nil) || (due != nil && !due.Equal(*i.DueOn)) {
			change("due_on", dateString(i.DueOn), dateString(due))
			i.DueOn = due
		}
	}
	if in.Release.Set && !same(i.ReleaseID, in.Release.Value) {
		if err := tx.checkRelease(ctx, i, in.Release.Value); err != nil {
			return i, err
		}
		change("release", i.ReleaseID, in.Release.Value)
		i.ReleaseID = in.Release.Value
	}
	if in.Labels != nil {
		if err := tx.setLabels(ctx, i, append([]uuid.UUID{}, *in.Labels...)); err != nil {
			return i, err
		}
		changes["labels"] = true
	}
	if in.Report != nil && i.SourceText != "" {
		i.Report, changes["report"] = raw(in.Report), true
	}
	if len(in.Files) > 0 {
		if err := tx.attach(ctx, in.Files, &i.ID, nil, nil); err != nil {
			return i, err
		}
		changes["files"] = true
	}
	if len(changes) == 0 {
		return i, nil
	}
	for _, field := range []string{"title", "body", "type"} {
		if changes[field] != nil && tx.actor.fieldSource() != domain.SourceCodex {
			if err := tx.mark(ctx, i, field, "", ""); err != nil {
				return i, err
			}
		}
	}
	if was.Type != i.Type && (i.ParentID != nil || was.Type != domain.TypeTask) {
		if err := tx.checkTree(ctx, i); err != nil {
			return i, err
		}
	}
	if x.Role < domain.RoleMember && changes["body"] != nil {
		i.SourceText = i.Body
	}
	i, err := tx.save(ctx, i)
	if err != nil {
		return i, err
	}
	if i.SourceText != was.SourceText || (i.Intake == domain.IntakePending && changes["report"] != nil) {
		if err := tx.reanalyse(ctx, i, false); err != nil {
			return i, err
		}
	}
	var mentioned []uuid.UUID
	if changes["title"] != nil || changes["body"] != nil {
		if mentioned, err = tx.syncRefs(ctx, x, i, nil, i.Title+"\n"+i.Body); err != nil {
			return i, err
		}
	}
	if err := tx.follow(ctx, i); err != nil {
		return i, err
	}
	kind := "edited"
	if changes["assignee"] != nil {
		kind = "assignee"
	}
	return i, tx.record(ctx, i, kind, map[string]any{"fields": changes, "mentioned": mentioned, "assignee": i.AssigneeID, "was_assignee": was.AssigneeID})
}

func dateString(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// serialize takes a transaction lock so graph checks cannot race.
func (tx *Tx) serialize(ctx context.Context, project uuid.UUID, what string) error {
	_, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, what+project.String())
	return err
}

func (s *Service) Favorite(ctx context.Context, a *Actor, kind, ref string, on bool) error {
	if err := a.personal(ScopePlanWrite); err != nil {
		return err
	}
	var target uuid.UUID
	switch kind {
	case "project":
		x, err := s.Project(ctx, a, strings.ToUpper(ref))
		if err != nil {
			return err
		}
		target = x.Project.ID
	case "issue":
		i, _, err := s.readable(ctx, a, ref, ReadIssues)
		if err != nil {
			return err
		}
		target = i.ID
	default:
		return domain.ErrNotFound
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		if on {
			if err := tx.AddFavorite(ctx, a.User.ID, kind, target); err != nil {
				return err
			}
		} else if _, err := tx.RemoveFavorite(ctx, a.User.ID, kind, target); err != nil {
			return err
		}
		return tx.personalEvent(ctx)
	})
}

func (tx *Tx) personalEvent(ctx context.Context) error {
	_, err := tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "personal", UserID: tx.actor.ID(), Data: raw(map[string]any{})})
	return err
}

func (s *Service) Follow(ctx context.Context, a *Actor, ref string, on bool) error {
	if a.User == nil {
		return domain.ErrUnauthorized
	}
	i, _, err := s.readable(ctx, a, ref, ReadIssues)
	if err != nil {
		return err
	}
	return translate(s.q.SetSubscription(ctx, a.User.ID, i.ID, !on))
}

func decode[T any](b json.RawMessage) T {
	var v T
	_ = json.Unmarshal(b, &v)
	return v
}
