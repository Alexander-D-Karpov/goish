package service

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type Position struct {
	Before          *uuid.UUID `json:"before_id,omitempty"`
	After           *uuid.UUID `json:"after_id,omitempty"`
	Edge            string     `json:"edge,omitempty" jsonschema:"first or last"`
	ExpectedVersion int64      `json:"expected_version,omitempty"`
}

func (p *Position) given() bool {
	return p != nil && (p.Before != nil || p.After != nil || p.Edge != "")
}

type Move struct {
	Version      int64      `json:"version"`
	StatusID     *uuid.UUID `json:"status_id,omitempty"`
	Group        string     `json:"group,omitempty"`
	Position     *Position  `json:"position,omitempty"`
	SourceView   string     `json:"source_view,omitempty" jsonschema:"project or personal"`
	PlanPosition *Position  `json:"plan_position,omitempty"`
	Resolution   string     `json:"resolution,omitempty"`
	Note         string     `json:"note,omitempty"`
	DuplicateOf  string     `json:"duplicate_of,omitempty"`
	Verification string     `json:"verification,omitempty" jsonschema:"how the fix was checked, required for fixed over MCP"`
	Exception    string     `json:"exception,omitempty" jsonschema:"why unfinished work is acceptable, maintainers only"`
	Confirm      bool       `json:"confirm,omitempty"`
}

type Moved struct {
	Key         string    `json:"key"`
	Version     int64     `json:"version"`
	StatusID    uuid.UUID `json:"status_id"`
	Group       string    `json:"group"`
	PlanVersion int64     `json:"plan_version,omitempty"`
	Resolution  *string   `json:"resolution"`
	ProjectID   uuid.UUID `json:"project_id"`
}

func (s *Service) Move(ctx context.Context, a *Actor, ref string, in Move) (Moved, error) {
	return run(ctx, s, a, "move_issue", in, func(tx *Tx) (Moved, error) { return tx.move(ctx, ref, in) })
}

func (tx *Tx) move(ctx context.Context, ref string, in Move) (Moved, error) {
	i, x, err := tx.open(ctx, ref, MoveIssue)
	if err != nil {
		return Moved{}, err
	}
	if i.Intake != domain.IntakeAccepted || i.StatusID == nil {
		return Moved{}, domain.Conflict("on_triage", "Accept the report before moving it")
	}
	from, err := tx.GetStatus(ctx, *i.StatusID)
	if err != nil {
		return Moved{}, err
	}
	to := from
	if in.StatusID == nil && in.SourceView == "personal" && in.Group != "" && in.Group != from.Grp {
		if err := tx.offerColumns(ctx, i.ProjectID, in.Group); err != nil {
			return Moved{}, err
		}
	}
	if in.StatusID != nil || in.Group != "" {
		if to, err = tx.status(ctx, i.ProjectID, in.StatusID, in.Group, ""); err != nil {
			return Moved{}, err
		}
	}
	ids := []uuid.UUID{from.ID, to.ID}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	locked, err := tx.LockStatuses(ctx, slices.Compact(ids))
	if err != nil {
		return Moved{}, err
	}
	if i, err = tx.LockIssue(ctx, i.ID); err != nil {
		return Moved{}, err
	}
	if i.Version != in.Version {
		return Moved{}, stale(in.Version, i.Version)
	}
	if *i.StatusID != from.ID || i.HiddenAt != nil || !slices.ContainsFunc(locked, func(s db.ProjectStatus) bool { return s.ID == to.ID }) {
		return Moved{}, domain.ErrConflict
	}
	changed := from.ID != to.ID
	if changed {
		if err := tx.checkMove(ctx, x, &i, from, to, in); err != nil {
			return Moved{}, err
		}
	}
	if changed || in.Position.given() {
		if i.Rank, err = tx.rankAt(ctx, to.ID, i.ID, in.Position); err != nil {
			return Moved{}, err
		}
	}
	i.StatusID = &to.ID
	out := Moved{Key: tx.s.issueRef(x.Project, i).Key, StatusID: to.ID, Group: to.Grp, ProjectID: x.Project.ID}
	if in.SourceView == "personal" && in.PlanPosition.given() {
		if out.PlanVersion, err = tx.personalMove(ctx, i, to.Grp, *in.PlanPosition); err != nil {
			return Moved{}, err
		}
	}
	if i, err = tx.save(ctx, i); err != nil {
		return Moved{}, err
	}
	out.Version, out.Resolution = i.Version, i.Resolution
	if !changed {
		_, err = tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "issue", ProjectID: &i.ProjectID, IssueID: &i.ID, ActorID: tx.actor.ID(), Version: i.Version, Data: raw(map[string]any{"change": "order"})})
		return out, err
	}
	data := map[string]any{"from": from.Name, "to": to.Name, "from_group": from.Grp, "to_group": to.Grp, "resolution": i.Resolution, "note": i.ResolutionNote, "verification": in.Verification}
	if in.Exception != "" {
		data["exception"] = in.Exception
	}
	if err := tx.record(ctx, i, "status", data); err != nil {
		return Moved{}, err
	}
	return out, tx.afterClose(ctx, i, from.Grp == domain.GroupDone, to.Grp == domain.GroupDone)
}

// offerColumns asks which column to use when a personal board stands for several of them.
func (tx *Tx) offerColumns(ctx context.Context, project uuid.UUID, group string) error {
	all, err := tx.ListStatuses(ctx, project)
	if err != nil {
		return err
	}
	var choice []map[string]any
	for _, st := range all {
		if st.Grp == group {
			choice = append(choice, map[string]any{"id": st.ID, "name": st.Name})
		}
	}
	if len(choice) < 2 {
		return nil
	}
	return domain.Conflict("choose_column", "Choose a column of the project").With(map[string]any{"columns": choice})
}

// checkMove applies the rules of finishing, reopening and starting work.
func (tx *Tx) checkMove(ctx context.Context, x Access, i *db.Issue, from, to db.ProjectStatus, in Move) error {
	if err := tx.checkLimit(ctx, to, 1, in.Confirm); err != nil {
		return err
	}
	if to.Grp == domain.GroupDone && from.Grp != domain.GroupDone {
		return tx.finish(ctx, x, i, in)
	}
	if from.Grp == domain.GroupDone && to.Grp != domain.GroupDone {
		i.ClosedAt, i.Resolution, i.ResolutionNote, i.DuplicateOf = nil, nil, "", nil
	}
	started := slices.Index(domain.Groups, to.Grp) >= slices.Index(domain.Groups, domain.GroupProgress)
	if !started {
		return nil
	}
	if i.Type == domain.TypeStory && to.Grp == domain.GroupProgress {
		c, err := tx.Criteria(ctx, i.ID)
		if err != nil {
			return err
		}
		if len(c) == 0 {
			return domain.Conflict("no_criteria", "Add at least one acceptance criterion before starting the story")
		}
	}
	if from.Grp == domain.GroupBacklog || from.Grp == domain.GroupTodo {
		blockers, err := tx.OpenBlockers(ctx, i.ID)
		if err != nil {
			return err
		}
		if len(blockers) > 0 && !in.Confirm {
			return domain.ErrConfirm.WithMessage("This issue is blocked by %s", refOf(blockers[0].Key, blockers[0].Number)).With(map[string]any{"reason": "blocked"})
		}
	}
	return nil
}

func refOf(key string, n int32) string { return domain.Ref{Project: key, Number: n}.String() }

func (tx *Tx) finish(ctx context.Context, x Access, i *db.Issue, in Move) error {
	if in.Resolution == "" {
		in.Resolution = defaultResolution(i.Type)
	}
	if !domain.In(domain.Resolutions, in.Resolution) {
		return domain.Invalid("resolution", "Choose a result from the list")
	}
	in.Note = strings.TrimSpace(in.Note)
	if len(in.Note) > commentLimit || len(in.Verification) > commentLimit {
		return domain.Invalid("note", "The text is longer than %d KB", commentLimit/1024)
	}
	if (in.Resolution == "declined" || in.Resolution == "cannot_reproduce") && in.Note == "" {
		return domain.Invalid("note", "Explain the decision")
	}
	if in.Resolution == "fixed" && tx.actor.Source == domain.SourceMCP && strings.TrimSpace(in.Verification) == "" {
		return domain.Invalid("verification", "Describe how the fix was checked")
	}
	if in.Resolution == "duplicate" {
		if err := tx.markDuplicate(ctx, i, in.DuplicateOf); err != nil {
			return err
		}
	}
	if err := tx.checkUnfinished(ctx, x, *i, in); err != nil {
		return err
	}
	i.Resolution, i.ResolutionNote, i.ClosedAt = &in.Resolution, in.Note, ptr(tx.s.now())
	return nil
}

func (tx *Tx) markDuplicate(ctx context.Context, i *db.Issue, target string) error {
	o, err := tx.s.issueByRef(ctx, tx.Queries, target)
	if err != nil || o.ProjectID != i.ProjectID || o.ID == i.ID || o.HiddenAt != nil {
		return domain.Invalid("duplicate_of", "Choose another issue of this project")
	}
	if err := tx.serialize(ctx, i.ProjectID, "duplicates"); err != nil {
		return err
	}
	loop, err := tx.DuplicatePath(ctx, o.ID, i.ID)
	if err != nil {
		return err
	}
	if loop {
		return domain.Conflict("cycle", "These issues would be duplicates of each other")
	}
	i.DuplicateOf = &o.ID
	return nil
}

func (tx *Tx) checkUnfinished(ctx context.Context, x Access, i db.Issue, in Move) error {
	children, err := tx.Children(ctx, &i.ID)
	if err != nil {
		return err
	}
	open := 0
	for _, c := range children {
		if c.ClosedAt == nil {
			open++
		}
	}
	if i.Type == domain.TypeStory || i.Type == domain.TypeEpic {
		criteria, err := tx.Criteria(ctx, i.ID)
		if err != nil {
			return err
		}
		waiting := 0
		for _, c := range criteria {
			if c.Result != "pass" {
				waiting++
			}
		}
		if (open > 0 || waiting > 0) && in.Resolution != "declined" && in.Resolution != "duplicate" {
			details := map[string]any{"open_children": open, "open_criteria": waiting}
			if strings.TrimSpace(in.Exception) == "" {
				return domain.Conflict("unfinished", "Accept every criterion and close the child issues first").With(details)
			}
			if x.Role < domain.RoleMaintainer {
				return domain.ErrForbidden
			}
			return tx.audit(ctx, "issue.exception", tx.s.issueRef(x.Project, i).Key, &x.Project.ID, map[string]any{"reason": in.Exception, "open_children": open, "open_criteria": waiting})
		}
		return nil
	}
	items, err := tx.Checklist(ctx, i.ID)
	if err != nil {
		return err
	}
	left := 0
	for _, c := range items {
		if !c.Done && (c.ChildID == nil || c.ChildClosed == nil) {
			left++
		}
	}
	if (left > 0 || open > 0) && !in.Confirm {
		return domain.ErrConfirm.WithMessage("%d checklist items and %d child issues are still open", left, open).With(map[string]any{"reason": "unfinished"})
	}
	return nil
}

// afterClose tells people that a blocker is gone or came back.
func (tx *Tx) afterClose(ctx context.Context, i db.Issue, was, is bool) error {
	if was == is {
		return nil
	}
	blocked, err := tx.BlockedBy(ctx, i.ID)
	if err != nil {
		return err
	}
	for _, b := range blocked {
		left, err := tx.OpenBlockers(ctx, b.ID)
		if err != nil {
			return err
		}
		kind := "unblocked"
		if !is {
			kind = "blocked"
		} else if len(left) > 0 {
			continue
		}
		if err := tx.record(ctx, b, kind, map[string]any{"by": i.ID, "assignee": b.AssigneeID}); err != nil {
			return err
		}
	}
	if i.ParentID != nil && !is {
		up, err := tx.Ancestors(ctx, i.ID)
		if err != nil {
			return err
		}
		for _, p := range up {
			parent, err := tx.GetIssue(ctx, p.ID)
			if err != nil {
				return err
			}
			if owner := parent.AssigneeID; owner != nil && (parent.Type == domain.TypeStory || parent.Type == domain.TypeEpic) {
				if err := tx.notify(ctx, "child_reopened", []uuid.UUID{*owner}, &parent, map[string]any{"child": i.ID}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// rankAt computes a shared position; the caller holds the lock of the column.
func (tx *Tx) rankAt(ctx context.Context, status, moving uuid.UUID, p *Position) (int64, error) {
	edge := func(sql string) (*int64, error) {
		var v *int64
		err := tx.QueryRow(ctx, sql, status, moving).Scan(&v)
		return v, err
	}
	if !p.given() || p.Edge == "last" {
		v, err := edge(`select max(rank) from issues where status_id = $1 and id <> $2`)
		return deref(v) + rankStep, err
	}
	if p.Edge == "first" {
		v, err := edge(`select min(rank) from issues where status_id = $1 and id <> $2`)
		return deref(v) - rankStep, err
	}
	for range 2 {
		rank, ok, err := tx.between(ctx, status, moving, p)
		if err != nil || ok {
			return rank, err
		}
		if err := tx.Renumber(ctx, &status); err != nil {
			return 0, err
		}
	}
	return 0, domain.ErrConflict
}

func (tx *Tx) between(ctx context.Context, status, moving uuid.UUID, p *Position) (int64, bool, error) {
	anchor, next := p.After, `select min(rank) from issues where status_id = $1 and id <> $2 and (rank, id) > ($3, $4)`
	if anchor == nil {
		anchor, next = p.Before, `select max(rank) from issues where status_id = $1 and id <> $2 and (rank, id) < ($3, $4)`
	}
	if *anchor == moving {
		return 0, false, domain.ErrConflict
	}
	var at int64
	if err := tx.QueryRow(ctx, `select rank from issues where id = $1 and status_id = $2 and hidden_at is null`, *anchor, status).Scan(&at); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, domain.ErrConflict.WithMessage("The neighbouring card moved, the board was refreshed")
		}
		return 0, false, err
	}
	var other *int64
	if err := tx.QueryRow(ctx, next, status, moving, at, *anchor).Scan(&other); err != nil {
		return 0, false, err
	}
	if other == nil {
		if p.After != nil {
			return at + rankStep, true, nil
		}
		return at - rankStep, true, nil
	}
	middle := at + (*other-at)/2
	return middle, middle != at && middle != *other, nil
}

type PlanResult struct {
	Version int64 `json:"plan_version"`
}

func (s *Service) SetPlanItem(ctx context.Context, a *Actor, ref string, on bool) error {
	if err := a.personal(ScopePlanWrite); err != nil {
		return err
	}
	i, _, err := s.readable(ctx, a, ref, ReadIssues)
	if err != nil {
		return err
	}
	if on && i.Intake != domain.IntakeAccepted {
		return domain.Conflict("on_triage", "Only accepted issues can be planned")
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		if on {
			if err := tx.AddPlanItem(ctx, a.User.ID, i.ID); err != nil {
				return err
			}
		} else if _, err := tx.RemovePlanItem(ctx, a.User.ID, i.ID); err != nil {
			return err
		}
		return tx.personalEvent(ctx)
	})
}

func (s *Service) ReorderPlan(ctx context.Context, a *Actor, ref string, p Position) (PlanResult, error) {
	return run(ctx, s, a, "reorder_plan", p, func(tx *Tx) (PlanResult, error) {
		if err := a.personal(ScopePlanWrite); err != nil {
			return PlanResult{}, err
		}
		i, _, err := tx.open(ctx, ref, ReadIssues)
		if err != nil {
			return PlanResult{}, err
		}
		if i.StatusID == nil || !p.given() {
			return PlanResult{}, domain.ErrConflict
		}
		st, err := tx.GetStatus(ctx, *i.StatusID)
		if err != nil {
			return PlanResult{}, err
		}
		v, err := tx.personalMove(ctx, i, st.Grp, p)
		if err == nil {
			err = tx.personalEvent(ctx)
		}
		return PlanResult{v}, err
	})
}

// personalMove writes ranks only for the moved card and neighbours that had none.
func (tx *Tx) personalMove(ctx context.Context, i db.Issue, group string, p Position) (int64, error) {
	user := tx.actor.User.ID
	v, err := tx.LockPersonalVersion(ctx, user)
	if err != nil {
		return 0, err
	}
	if p.ExpectedVersion != 0 && p.ExpectedVersion != v {
		return 0, domain.ErrConflict.WithMessage("Your board changed in another window")
	}
	rows, err := tx.Query(ctx, `select i.id, r.rank from issues i join project_statuses s on s.id = i.status_id join projects p on p.id = i.project_id
		left join personal_ranks r on r.user_id = $1 and r.issue_id = i.id and r.grp = s.grp
		where s.grp = $2 and i.id <> $3 and i.hidden_at is null and i.intake = 'accepted' and i.project_id in (select visible_projects($1, null))
		and (i.assignee_id = $1 or r.rank is not null or exists (select 1 from plan_items x where x.user_id = $1 and x.issue_id = i.id)
			or i.id in ($4, $5) or i.project_id in (select b.project_id from board_projects b where b.user_id = $1))
		order by `+personalOrder, user, group, i.ID, deref(p.Before), deref(p.After))
	if err != nil {
		return 0, err
	}
	type entry struct {
		ID   uuid.UUID
		Rank *int64
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
	if err != nil {
		return 0, err
	}
	at := 0
	switch {
	case p.Edge == "last":
		at = len(list)
	case p.After != nil, p.Before != nil:
		anchor := p.After
		if anchor == nil {
			anchor = p.Before
		}
		if at = slices.IndexFunc(list, func(e entry) bool { return e.ID == *anchor }); at < 0 {
			return 0, domain.ErrConflict.WithMessage("The neighbouring card moved, the board was refreshed")
		}
		if p.After != nil {
			at++
		}
	}
	last := int64(0)
	for n := range list[:min(at+1, len(list))] {
		if e := &list[n]; e.Rank == nil && n < at {
			e.Rank = ptr(last + rankStep)
			if err := tx.SetPersonalRank(ctx, user, group, e.ID, *e.Rank); err != nil {
				return 0, err
			}
		}
		last = deref(list[n].Rank)
	}
	low, high := int64(0), int64(0)
	if at > 0 {
		low = *list[at-1].Rank
	}
	switch {
	case at < len(list) && list[at].Rank != nil:
		high = *list[at].Rank
		if at == 0 {
			low = high - 2*rankStep
		}
	default:
		high = low + 2*rankStep
	}
	if high-low < 2 {
		for n, e := range list {
			if err := tx.SetPersonalRank(ctx, user, group, e.ID, rankStep*int64(n+1)); err != nil {
				return 0, err
			}
		}
		low, high = rankStep*int64(at), rankStep*int64(at+1)
	}
	if err := tx.SetPersonalRank(ctx, user, group, i.ID, low+(high-low)/2); err != nil {
		return 0, err
	}
	return tx.BumpPersonalVersion(ctx, user)
}

type Claim struct {
	Version int64 `json:"version"`
	Start   bool  `json:"start,omitempty"`
}

func (s *Service) Claim(ctx context.Context, a *Actor, ref string, in Claim) (IssueRef, error) {
	return run(ctx, s, a, "claim_issue", in, func(tx *Tx) (IssueRef, error) {
		i, x, err := tx.lock(ctx, ref, ClaimIssue, in.Version)
		if err != nil {
			return IssueRef{}, err
		}
		if i.AssigneeID != nil && *i.AssigneeID != a.User.ID {
			return IssueRef{}, domain.Conflict("taken", "Someone already took this issue")
		}
		if i.Intake != domain.IntakeAccepted || i.ClosedAt != nil {
			return IssueRef{}, domain.Conflict("not_open", "This issue is not open")
		}
		i, err = tx.assign(ctx, i)
		return s.issueRef(x.Project, i), err
	})
}

func (tx *Tx) assign(ctx context.Context, i db.Issue) (db.Issue, error) {
	was := i.AssigneeID
	i.AssigneeID = &tx.actor.User.ID
	i, err := tx.save(ctx, i)
	if err != nil {
		return i, err
	}
	if err := tx.Subscribe(ctx, tx.actor.User.ID, i.ID); err != nil {
		return i, err
	}
	return i, tx.record(ctx, i, "assignee", map[string]any{"assignee": i.AssigneeID, "was_assignee": was})
}

type ClaimNext struct {
	Project        string   `json:"project"`
	FromGroup      string   `json:"from_group,omitempty"`
	Types          []string `json:"types,omitempty"`
	OnlyUnassigned *bool    `json:"only_unassigned,omitempty"`
}

type Claimed struct {
	Item      *IssueRef `json:"item"`
	Reason    string    `json:"reason,omitempty"`
	ProjectID uuid.UUID `json:"project_id"`
}

// ClaimNext gives the caller the next free issue; parallel agents never share one.
func (s *Service) ClaimNext(ctx context.Context, a *Actor, in ClaimNext) (Claimed, error) {
	return run(ctx, s, a, "claim_next_issue", in, func(tx *Tx) (Claimed, error) {
		p, err := tx.GetProjectByKey(ctx, strings.ToUpper(in.Project))
		if err != nil {
			return Claimed{}, err
		}
		x, err := tx.require(ctx, p.ID, ClaimIssue)
		if err != nil {
			return Claimed{}, err
		}
		if err := x.check(MoveIssue); err != nil {
			return Claimed{}, err
		}
		if in.OnlyUnassigned != nil && !*in.OnlyUnassigned {
			return Claimed{}, domain.Invalid("only_unassigned", "Only free issues can be taken")
		}
		if in.FromGroup == "" {
			in.FromGroup = domain.GroupTodo
		}
		if !domain.In(domain.Groups[:3], in.FromGroup) {
			return Claimed{}, domain.Invalid("from_group", "Choose backlog or todo")
		}
		if len(in.Types) == 0 {
			in.Types = append(slices.Clone(domain.WorkTypes), domain.TypeSubtask)
		}
		to, err := tx.DefaultStatus(ctx, p.ID, domain.GroupProgress)
		if err != nil {
			return Claimed{}, err
		}
		out := Claimed{ProjectID: p.ID}
		if _, err := tx.LockStatuses(ctx, []uuid.UUID{to.ID}); err != nil {
			return out, err
		}
		if err := tx.checkLimit(ctx, to, 1, true); err != nil {
			out.Reason = "wip_limit"
			return out, nil
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx, `select i.id from issues i join project_statuses s on s.id = i.status_id
			where i.project_id = $1 and s.grp = $2 and i.type = any ($3) and i.assignee_id is null and i.closed_at is null and i.hidden_at is null and i.intake = 'accepted'
			and not exists (select 1 from issue_links l join issues b on b.id = l.from_id where l.kind = 'blocks' and l.to_id = i.id and b.closed_at is null and b.hidden_at is null)
			and not exists (select 1 from issues c where c.parent_id = i.id and c.hidden_at is null and c.closed_at is null)
			order by array_position(array['urgent', 'high', 'normal', 'low', 'none'], i.priority), i.due_on nulls last, s.position, i.rank, i.number limit 1 for no key update of i skip locked`, p.ID, in.FromGroup, in.Types).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			out.Reason = "empty"
			return out, nil
		}
		if err != nil {
			return out, err
		}
		i, err := tx.GetIssue(ctx, id)
		if err != nil {
			return out, err
		}
		from, err := tx.GetStatus(ctx, *i.StatusID)
		if err != nil {
			return out, err
		}
		if i.Rank, err = tx.rankAt(ctx, to.ID, i.ID, nil); err != nil {
			return out, err
		}
		i.StatusID = &to.ID
		if i, err = tx.assign(ctx, i); err != nil {
			return out, err
		}
		out.Item = ptr(s.issueRef(p, i))
		return out, tx.record(ctx, i, "status", map[string]any{"from": from.Name, "to": to.Name, "from_group": from.Grp, "to_group": to.Grp})
	})
}

type BatchChange struct {
	Items    []BatchItem        `json:"items"`
	StatusID *uuid.UUID         `json:"status_id,omitempty"`
	Group    string             `json:"group,omitempty"`
	Assignee domain.Opt[string] `json:"assignee,omitzero"`
	Labels   *[]uuid.UUID       `json:"labels,omitempty"`
	Priority string             `json:"priority,omitempty"`
	Reason   string             `json:"reason,omitempty"`
	Confirm  bool               `json:"confirm,omitempty"`
	Preview  bool               `json:"preview,omitempty"`
}

type BatchItem struct {
	Issue   string `json:"issue"`
	Version int64  `json:"version"`
}

type BatchResult struct {
	Changed   []IssueRef        `json:"changed"`
	Errors    map[string]string `json:"errors,omitempty"`
	Preview   bool              `json:"preview"`
	ProjectID uuid.UUID         `json:"project_id"`
}

var errPreview = domain.Conflict("preview", "Preview only")

// Batch changes 1 to 100 issues of one project or none of them.
func (s *Service) Batch(ctx context.Context, a *Actor, in BatchChange) (BatchResult, error) {
	var preview BatchResult
	out, err := run(ctx, s, a, "batch", in, func(tx *Tx) (BatchResult, error) {
		r, err := tx.batch(ctx, in)
		if err == nil && in.Preview {
			preview, err = r, errPreview
		}
		return r, err
	})
	if errors.Is(err, errPreview) {
		preview.Preview = true
		return preview, nil
	}
	return out, err
}

func (tx *Tx) batch(ctx context.Context, in BatchChange) (BatchResult, error) {
	var out BatchResult
	if len(in.Items) < 1 || len(in.Items) > 100 {
		return out, domain.Invalid("items", "Choose from 1 to 100 issues")
	}
	failed := map[string]string{}
	for _, item := range in.Items {
		i, x, err := tx.open(ctx, item.Issue, BatchIssues)
		if err != nil {
			return out, err
		}
		if out.ProjectID != uuid.Nil && out.ProjectID != x.Project.ID {
			return out, domain.Invalid("items", "Choose issues of one project")
		}
		out.ProjectID = x.Project.ID
		ref, err := tx.batchOne(ctx, x, i, item, in)
		if err != nil {
			failed[tx.s.issueRef(x.Project, i).Key] = domain.AsError(err).Error()
			continue
		}
		out.Changed = append(out.Changed, ref)
	}
	if len(failed) > 0 {
		return out, domain.Conflict("batch_failed", "Nothing was changed, some issues have problems").With(map[string]any{"errors": failed})
	}
	return out, nil
}

func (tx *Tx) batchOne(ctx context.Context, x Access, i db.Issue, item BatchItem, in BatchChange) (IssueRef, error) {
	version := item.Version
	if in.StatusID != nil || in.Group != "" {
		m, err := tx.move(ctx, i.ID.String(), Move{Version: version, StatusID: in.StatusID, Group: in.Group, Confirm: in.Confirm})
		if err != nil {
			return IssueRef{}, err
		}
		version = m.Version
	}
	i, _, err := tx.lock(ctx, i.ID.String(), BatchIssues, version)
	if err != nil {
		return IssueRef{}, err
	}
	if in.Assignee.Set || in.Labels != nil {
		if i, err = tx.updateIssue(ctx, x, i, UpdateIssue{Assignee: in.Assignee, Labels: in.Labels}); err != nil {
			return IssueRef{}, err
		}
	}
	if in.Priority != "" {
		if err := x.check(PrioritizeIssue); err != nil {
			return IssueRef{}, err
		}
		if !domain.In(domain.Priorities, in.Priority) {
			return IssueRef{}, domain.Invalid("priority", "Choose a priority from the list")
		}
		was := i.Priority
		i.Priority = in.Priority
		if err := tx.mark(ctx, i, "priority", in.Reason, was); err != nil {
			return IssueRef{}, err
		}
		if i, err = tx.save(ctx, i); err != nil {
			return IssueRef{}, err
		}
		if err := tx.record(ctx, i, "priority", map[string]any{"from": was, "to": in.Priority, "reason": in.Reason}); err != nil {
			return IssueRef{}, err
		}
	}
	return tx.s.issueRef(x.Project, i), nil
}
