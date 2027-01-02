package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type LabelView struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Hue  string    `json:"hue"`
}

// Card is everything a list or a board needs to draw an issue.
type Card struct {
	ID             uuid.UUID        `json:"id"`
	Project        string           `json:"project"`
	ProjectName    string           `json:"project_name"`
	Hue            string           `json:"hue"`
	Number         int32            `json:"number"`
	Title          string           `json:"title"`
	Type           string           `json:"type"`
	Priority       string           `json:"priority"`
	Severity       *string          `json:"severity"`
	Intake         string           `json:"intake_state"`
	NeedsReply     bool             `json:"needs_reply"`
	StatusID       *uuid.UUID       `json:"status_id"`
	Status         string           `json:"status"`
	Group          string           `json:"group"`
	StatusHue      string           `json:"-"`
	Resolution     *string          `json:"resolution"`
	EstLikely      *int32           `json:"-"`
	EstMin         *int32           `json:"-"`
	EstMax         *int32           `json:"-"`
	EstScope       *string          `json:"-"`
	EstConfidence  *string          `json:"-"`
	Estimate       *domain.Estimate `json:"estimate" db:"-"`
	AssigneeID     *uuid.UUID       `json:"assignee_id"`
	Assignee       string           `json:"assignee"`
	AssigneeName   string           `json:"assignee_name"`
	AuthorID       uuid.UUID        `json:"author_id"`
	Author         string           `json:"author"`
	DueOn          *time.Time       `json:"-"`
	Due            string           `json:"due_on,omitempty" db:"-"`
	Overdue        bool             `json:"overdue"`
	Labels         []LabelView      `json:"labels"`
	ChecksDone     int64            `json:"checklist_done"`
	ChecksTotal    int64            `json:"checklist_total"`
	Blockers       []string         `json:"blocked_by"`
	Children       int64            `json:"children"`
	ParentID       *uuid.UUID       `json:"parent_id"`
	ParentNumber   *int32           `json:"-"`
	ParentTitle    *string          `json:"parent_title"`
	ReleaseID      *uuid.UUID       `json:"release_id"`
	Release        *string          `json:"release"`
	Version        int64            `json:"version"`
	Risk           bool             `json:"-"`
	AnalysisState  string           `json:"-"`
	Planned        bool             `json:"in_plan"`
	Hidden         bool             `json:"hidden,omitempty"`
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`
	LastActivityAt time.Time        `json:"last_activity_at"`
	ClosedAt       *time.Time       `json:"closed_at"`
	Cursor         []string         `json:"-"`
}

func (c Card) Key() string { return refOf(c.Project, c.Number) }

func (c Card) ParentKey() string {
	if c.ParentNumber == nil {
		return ""
	}
	return refOf(c.Project, *c.ParentNumber)
}

func (c Card) MarshalJSON() ([]byte, error) {
	type plain Card
	return json.Marshal(struct {
		Key    string `json:"key"`
		Parent string `json:"parent,omitempty"`
		plain
	}{c.Key(), c.ParentKey(), plain(c)})
}

const cardColumns = `i.id, p.key as project, p.name as project_name, p.hue, i.number, i.title, i.type, i.priority, i.severity, i.intake, i.needs_reply, i.status_id,
	coalesce(s.name, '') as status, coalesce(s.grp, '') as "group", coalesce(s.hue, 'gray') as status_hue, i.resolution, i.est_likely, i.est_min, i.est_max, i.est_scope, i.est_confidence,
	i.assignee_id, coalesce(ua.login, '') as assignee, coalesce(ua.name, '') as assignee_name, i.author_id, uc.login as author, i.due_on,
	coalesce(i.closed_at is null and i.due_on < (now() at time zone p.tz)::date, false) as overdue,
	coalesce((select jsonb_agg(jsonb_build_object('id', l.id, 'name', l.name, 'hue', l.hue) order by l.name) from issue_labels il join labels l on l.id = il.label_id where il.issue_id = i.id), '[]') as labels,
	ck.checks_done, ck.checks_total,
	array(select p.key || '-' || b.number from issue_links l join issues b on b.id = l.from_id where l.kind = 'blocks' and l.to_id = i.id and b.closed_at is null and b.hidden_at is null order by b.number) as blockers,
	(select count(*) from issues c where c.parent_id = i.id and c.hidden_at is null) as children,
	i.parent_id, par.number as parent_number, par.title as parent_title, i.release_id, rel.name as release, i.version, i.risk, i.analysis_state,
	pl.user_id is not null as planned, i.hidden_at is not null as hidden, i.created_at, i.updated_at, i.last_activity_at, i.closed_at`

const cardJoins = ` join projects p on p.id = i.project_id left join project_statuses s on s.id = i.status_id left join users ua on ua.id = i.assignee_id join users uc on uc.id = i.author_id
	left join issues par on par.id = i.parent_id and par.hidden_at is null left join releases rel on rel.id = i.release_id
	left join plan_items pl on pl.issue_id = i.id and pl.user_id = $1 left join personal_ranks r on r.issue_id = i.id and r.user_id = $1 and r.grp = s.grp
	cross join lateral (select count(*) filter (where c.done) as checks_done, count(*) as checks_total from checklist_items c where c.issue_id = i.id and c.deleted_at is null) ck`

const countJoins = ` from issues i join projects p on p.id = i.project_id left join project_statuses s on s.id = i.status_id
	left join plan_items pl on pl.issue_id = i.id and pl.user_id = $1 left join personal_ranks r on r.issue_id = i.id and r.user_id = $1 and r.grp = s.grp`

func newQuery(a *Actor, scope string) *query {
	q := &query{}
	me := q.arg(a.ID())
	q.and("i.hidden_at is null")
	q.and("i.project_id in (select visible_projects(" + me + "::uuid, " + q.arg(a.reach(scope)) + "::uuid[]))")
	return q
}

// insideQuery reads one project whose access is already checked, which lets PostgreSQL use the board index.
func insideQuery(a *Actor, project uuid.UUID) *query {
	q := &query{}
	q.arg(a.ID())
	q.and("i.hidden_at is null and i.project_id = " + q.arg(project))
	return q
}

func (f Filter) start(a *Actor) *query {
	if f.inside != nil {
		return insideQuery(a, *f.inside)
	}
	return newQuery(a, cmp.Or(f.scope, ScopeIssuesRead))
}

type Page struct {
	Items []Card `json:"items"`
	Next  string `json:"next_cursor"`
	Total int64  `json:"total,omitempty"`
}

func (s *Service) Issues(ctx context.Context, a *Actor, f Filter) (Page, error) {
	if err := s.canList(ctx, a, f); err != nil {
		return Page{}, err
	}
	return s.cards(ctx, a, f, nil)
}

// canList keeps token scopes honest: every listed project must allow reading issues.
func (s *Service) canList(ctx context.Context, a *Actor, f Filter) error {
	if a.Grant == nil {
		return nil
	}
	if reach := a.reach(ScopeIssuesRead); len(f.Projects) == 0 && reach != nil && len(reach) == 0 {
		return domain.ErrForbidden
	}
	for _, key := range f.Projects {
		if _, err := s.Allowed(ctx, a, strings.ToUpper(key), ReadIssues); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) cards(ctx context.Context, a *Actor, f Filter, narrow func(*query)) (Page, error) {
	var page Page
	if f.Limit <= 0 {
		f.Limit = 30
	}
	if f.Limit > 100 && !f.internal {
		f.Limit = 100
	}
	q := f.start(a)
	if err := f.apply(q, s.now()); err != nil {
		return page, err
	}
	if narrow != nil {
		narrow(q)
	}
	keys, down := append(f.order(q), sortKey{"i.id", "uuid"}), f.newestFirst()
	if f.Cursor != "" {
		if err := f.after(a, q, keys, down); err != nil {
			return page, err
		}
	}
	rows, err := s.pick(ctx, q, keys, down, "", f.Limit+1)
	if err != nil {
		return page, err
	}
	page.Items, page.Next = f.cut(a, rows)
	return page, nil
}

// pick finds the first rows of every part with a narrow query, so labels and counters are loaded only for visible cards.
func (s *Service) pick(ctx context.Context, q *query, keys []sortKey, down bool, part string, limit int) ([]Card, error) {
	cols, order, texts := make([]string, len(keys)), make([]string, len(keys)), make([]string, len(keys))
	for n, k := range keys {
		cols[n], order[n], texts[n] = fmt.Sprintf("%s as k%d", k.expr, n), k.expr, fmt.Sprintf("k%d::text", n)
		if down {
			order[n] += " desc"
		}
	}
	fields, by, most := strings.Join(cols, ", "), strings.Join(order, ", "), q.arg(limit)
	from := countJoins + " where " + strings.Join(q.where, " and ")
	inner := "select i.id, " + fields + from + " order by " + by + " limit " + most
	if part != "" {
		inner = "select * from (select i.id, row_number() over (partition by " + part + " order by " + by + ") as n, " + fields + from + ") i where n <= " + most + " order by n"
	}
	rows, err := many[Card](ctx, s.pool, "with picked as materialized (select i.id, array["+strings.Join(texts, ", ")+"] as cursor, row_number() over () as place from ("+inner+") i) select "+
		cardColumns+", picked.cursor from picked join issues i on i.id = picked.id"+cardJoins+" order by picked.place", q.args...)
	for n := range rows {
		rows[n].fill()
	}
	return rows, err
}

// cut drops the extra row that only tells whether there is a next page.
func (f Filter) cut(a *Actor, rows []Card) ([]Card, string) {
	if len(rows) <= f.Limit {
		return rows, ""
	}
	rows = rows[:f.Limit]
	return rows, f.encodeCursor(a, rows[len(rows)-1].Cursor)
}

func (c *Card) fill() {
	c.Due = dateString(c.DueOn)
	if c.EstLikely != nil {
		c.Estimate = &domain.Estimate{Scope: *c.EstScope, Min: *c.EstMin, Likely: *c.EstLikely, Max: *c.EstMax, Confidence: *c.EstConfidence}
	}
}

// sum is what the head of a column shows: how many issues match and how much work they hold.
type sum struct{ Count, Minutes int64 }

func (s *Service) sum(ctx context.Context, a *Actor, f Filter, narrow func(*query)) (sum, error) {
	all, err := s.sums(ctx, a, f, narrow, "''")
	return all[""], err
}

// sums counts every column of a board in one pass.
func (s *Service) sums(ctx context.Context, a *Actor, f Filter, narrow func(*query), by string) (map[string]sum, error) {
	q := f.start(a)
	if err := f.apply(q, s.now()); err != nil {
		return nil, err
	}
	if narrow != nil {
		narrow(q)
	}
	rows, err := s.pool.Query(ctx, "select "+by+", count(*), coalesce(sum(i.est_likely), 0)"+countJoins+" where "+strings.Join(q.where, " and ")+" group by 1", q.args...)
	if err != nil {
		return nil, translate(err)
	}
	out := map[string]sum{}
	var key string
	var n sum
	_, err = pgx.ForEachRow(rows, []any{&key, &n.Count, &n.Minutes}, func() error { out[key] = n; return nil })
	return out, translate(err)
}

func (s *Service) count(ctx context.Context, a *Actor, f Filter, narrow func(*query)) (int64, error) {
	n, err := s.sum(ctx, a, f, narrow)
	return n.Count, err
}

// Card loads one issue for a live update of a page.
func (s *Service) Card(ctx context.Context, a *Actor, ref string) (Card, error) {
	i, _, err := s.readable(ctx, a, ref, ReadIssues)
	if err != nil {
		return Card{}, err
	}
	c, err := one[Card](ctx, s.pool, "select "+cardColumns+", '{}'::text[] as cursor from issues i"+cardJoins+" where i.id = $2", a.ID(), i.ID)
	c.fill()
	return c, err
}

type Column struct {
	ID      *uuid.UUID `json:"id"`
	Name    string     `json:"name"`
	Group   string     `json:"group"`
	Hue     string     `json:"hue"`
	Limit   *int32     `json:"wip_limit,omitempty"`
	Mode    string     `json:"wip_mode,omitempty"`
	Total   int64      `json:"total"`
	Load    int64      `json:"load"`
	Minutes int64      `json:"minutes"`
	Cards   []Card     `json:"items"`
	Next    string     `json:"next_cursor"`
	Hidden  int64      `json:"older,omitempty"`
}

const (
	boardPage  = 20
	doneWindow = 14 * 24 * time.Hour
)

type Board struct {
	Columns []Column `json:"columns"`
	Version int64    `json:"plan_version,omitempty"`
	CanMove bool     `json:"can_move"`
}

func (s *Service) recent(all bool) func(*query) {
	return func(q *query) {
		if !all {
			q.and("(i.closed_at is null or i.closed_at > " + q.arg(s.now().Add(-doneWindow)) + ")")
		}
	}
}

func (s *Service) ProjectBoard(ctx context.Context, a *Actor, key string, f Filter, allDone bool) (Board, Access, error) {
	x, err := s.Allowed(ctx, a, key, ReadIssues)
	if err != nil {
		return Board{}, x, err
	}
	statuses, err := s.q.ListStatuses(ctx, x.Project.ID)
	if err != nil {
		return Board{}, x, translate(err)
	}
	if len(f.Groups) > 0 {
		statuses = slices.DeleteFunc(statuses, func(st db.ProjectStatus) bool { return !slices.Contains(f.Groups, st.Grp) })
	}
	out := Board{CanMove: x.Can(MoveIssue)}
	out.Columns, err = s.projectColumns(ctx, a, x, statuses, f, allDone)
	return out, x, err
}

func (s *Service) projectColumns(ctx context.Context, a *Actor, x Access, statuses []db.ProjectStatus, f Filter, allDone bool) ([]Column, error) {
	const by = "i.status_id::text"
	narrowed := f.Active()
	f.inside, f.Projects, f.Groups, f.Statuses, f.State, f.view, f.Limit = &x.Project.ID, nil, nil, nil, "all", "board", boardPage
	if len(statuses) == 1 {
		f.Statuses = []string{statuses[0].ID.String()}
	}
	if f.Sort == "" || f.Sort == "manual" {
		f.Sort = "rank"
	}
	shown, err := s.sums(ctx, a, f, s.recent(allDone), by)
	if err != nil {
		return nil, err
	}
	all := shown
	if !allDone {
		if all, err = s.sums(ctx, a, f, nil, by); err != nil {
			return nil, err
		}
	}
	load := all
	if narrowed {
		if load, err = s.sums(ctx, a, Filter{inside: f.inside, State: "all"}, nil, by); err != nil {
			return nil, err
		}
	}
	out := make([]Column, len(statuses))
	for n, st := range statuses {
		id := st.ID.String()
		f.Statuses = []string{id}
		page, err := s.cards(ctx, a, f, s.recent(allDone))
		if err != nil {
			return nil, err
		}
		out[n] = Column{ID: &st.ID, Name: st.Name, Group: st.Grp, Hue: st.Hue, Limit: st.WipLimit, Mode: st.WipMode, Total: shown[id].Count, Minutes: shown[id].Minutes, Hidden: all[id].Count - shown[id].Count, Load: load[id].Count, Cards: page.Items, Next: page.Next}
	}
	return out, nil
}

// ProjectColumn returns the next page of one board column.
func (s *Service) ProjectColumn(ctx context.Context, a *Actor, key string, status uuid.UUID, f Filter, allDone bool) (Column, Access, error) {
	x, err := s.Allowed(ctx, a, key, ReadIssues)
	if err != nil {
		return Column{}, x, err
	}
	st, err := s.q.GetStatus(ctx, status)
	if err != nil || st.ProjectID != x.Project.ID {
		return Column{}, x, domain.ErrNotFound
	}
	c, err := s.projectColumns(ctx, a, x, []db.ProjectStatus{st}, f, allDone)
	if err != nil {
		return Column{}, x, err
	}
	return c[0], x, nil
}

var PersonalModes = []string{"plan", "assigned", "projects"}

var groupTitles = map[string]string{"backlog": "Backlog", "todo": "To do", "in_progress": "In progress", "review": "Review", "testing": "Testing", "done": "Done"}

func (s *Service) personalColumns(ctx context.Context, a *Actor, mode string, groups []string, f Filter, allDone bool) ([]Column, error) {
	narrow := s.personalScope(mode, allDone)
	f.Groups, f.Statuses, f.State, f.Sort, f.Limit, f.view = groups, nil, "all", "personal", boardPage, "me/"+mode
	if f.Cursor != "" {
		page, err := s.cards(ctx, a, f, narrow)
		return []Column{{Name: groupTitles[groups[0]], Group: groups[0], Cards: page.Items, Next: page.Next}}, err
	}
	sums, err := s.sums(ctx, a, f, narrow, "s.grp")
	if err != nil {
		return nil, err
	}
	q := f.start(a)
	if err := f.apply(q, s.now()); err != nil {
		return nil, err
	}
	narrow(q)
	rows, err := s.pick(ctx, q, append(f.order(q), sortKey{"i.id", "uuid"}), false, "s.grp", f.Limit+1)
	if err != nil {
		return nil, err
	}
	out := make([]Column, len(groups))
	for n, g := range groups {
		f.Groups = []string{g}
		cards := []Card{}
		for _, c := range rows {
			if c.Group == g {
				cards = append(cards, c)
			}
		}
		out[n] = Column{Name: groupTitles[g], Group: g, Total: sums[g].Count, Minutes: sums[g].Minutes}
		out[n].Cards, out[n].Next = f.cut(a, cards)
	}
	return out, nil
}

// planned lists the two sources separately, because "or" over a join would read every issue.
const planned = "i.id in (select x.id from issues x where x.assignee_id = $1 and x.hidden_at is null union all select x.issue_id from plan_items x where x.user_id = $1)"

// personalScope chooses which issues belong to a personal board.
func (s *Service) personalScope(mode string, allDone bool) func(*query) {
	return func(q *query) {
		q.and("p.archived_at is null")
		switch mode {
		case "assigned":
			q.and("i.assignee_id = $1")
		case "projects":
			q.and("i.project_id in (select b.project_id from board_projects b where b.user_id = $1)")
		default:
			q.and(planned)
		}
		s.recent(allDone)(q)
	}
}

func (s *Service) canPlan(a *Actor, mode string) error {
	if err := a.personal(ScopePlanRead); err != nil {
		return err
	}
	if !domain.In(PersonalModes, mode) {
		return domain.Invalid("mode", "Choose a view from the list")
	}
	return s.canList(context.Background(), a, Filter{})
}

func (s *Service) PersonalBoard(ctx context.Context, a *Actor, mode string, f Filter, allDone bool) (Board, error) {
	if err := s.canPlan(a, mode); err != nil {
		return Board{}, err
	}
	groups := domain.Groups
	if len(f.Groups) > 0 {
		groups = f.Groups
	}
	out := Board{CanMove: true}
	var err error
	if out.Columns, err = s.personalColumns(ctx, a, mode, groups, f, allDone); err != nil {
		return out, err
	}
	out.Version, err = s.q.PersonalVersion(ctx, a.User.ID)
	return out, translate(err)
}

func (s *Service) PersonalColumn(ctx context.Context, a *Actor, mode, group string, f Filter, allDone bool) (Column, error) {
	if err := s.canPlan(a, mode); err != nil {
		return Column{}, err
	}
	if !domain.In(domain.Groups, group) {
		return Column{}, domain.ErrNotFound
	}
	c, err := s.personalColumns(ctx, a, mode, []string{group}, f, allDone)
	if err != nil {
		return Column{}, err
	}
	return c[0], nil
}

// MyTasks lists open work of the plan as one sequence.
func (s *Service) MyTasks(ctx context.Context, a *Actor, f Filter) (Page, error) {
	if err := s.canPlan(a, "plan"); err != nil {
		return Page{}, err
	}
	f.Sort, f.view = "personal", "tasks"
	return s.cards(ctx, a, f, func(q *query) {
		q.and("p.archived_at is null and " + planned)
	})
}

func (s *Service) Favorites(ctx context.Context, a *Actor) ([]Card, []ProjectView, error) {
	if err := a.personal(ScopePlanRead); err != nil {
		return nil, nil, err
	}
	page, err := s.cards(ctx, a, Filter{State: "all", Limit: 200, internal: true}, func(q *query) {
		q.and("exists (select 1 from favorites v where v.user_id = $1 and v.kind = 'issue' and v.target_id = i.id)")
	})
	if err != nil {
		return nil, nil, err
	}
	all, err := s.Projects(ctx, a, "", "")
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.pool.Query(ctx, `select target_id from favorites where user_id = $1 and kind = 'project'`, a.User.ID)
	if err != nil {
		return nil, nil, translate(err)
	}
	defer rows.Close()
	marked := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, nil, err
		}
		marked[id] = true
	}
	return page.Items, slices.DeleteFunc(all, func(p ProjectView) bool { return !marked[p.ID] }), rows.Err()
}

// Counters are the numbers next to the menu items.
type Counters struct {
	Triage     int64 `json:"triage"`
	Overdue    int64 `json:"overdue"`
	Unassigned int64 `json:"unassigned"`
	Unread     int64 `json:"unread"`
}

func (s *Service) Counters(ctx context.Context, a *Actor) (Counters, error) {
	var c Counters
	if a.User == nil {
		return c, nil
	}
	err := s.pool.QueryRow(ctx, `with mine as (select p.id, p.tz, p.owner_id = $1 or m.role = 'maintainer' as decides from projects p left join members m on m.project_id = p.id and m.user_id = $1
			where p.archived_at is null and (p.owner_id = $1 or m.role in ('member', 'maintainer')))
		select (select count(*) from issues i join mine on mine.id = i.project_id where mine.decides and i.intake = 'pending' and i.hidden_at is null)
			+ (select count(*) from complaints c join mine on mine.id = c.project_id where mine.decides and c.resolved_at is null),
		(select count(*) from issues i join mine on mine.id = i.project_id where i.closed_at is null and i.intake = 'accepted' and i.hidden_at is null and i.assignee_id = $1 and i.due_on < (now() at time zone mine.tz)::date),
		(select count(*) from issues i join mine on mine.id = i.project_id where i.closed_at is null and i.intake = 'accepted' and i.hidden_at is null and i.assignee_id is null)`, a.User.ID).
		Scan(&c.Triage, &c.Overdue, &c.Unassigned)
	if err != nil {
		return c, translate(err)
	}
	c.Unread, err = s.q.UnreadCount(ctx, a.User.ID)
	return c, translate(err)
}

type TriageQueue struct {
	Items      []Card                 `json:"items"`
	Held       []db.ListHeldRow       `json:"held"`
	Complaints []db.ListComplaintsRow `json:"complaints"`
	Next       string                 `json:"next_cursor"`
}

// decides lists projects where the actor makes triage decisions.
func (s *Service) decides(ctx context.Context, a *Actor, key string, p Perm) ([]uuid.UUID, []string, error) {
	if a.User == nil {
		return nil, nil, domain.ErrUnauthorized
	}
	if key != "" {
		x, err := s.Allowed(ctx, a, strings.ToUpper(key), p)
		return []uuid.UUID{x.Project.ID}, []string{x.Project.Key}, err
	}
	if a.Grant != nil {
		if err := a.personal(p.scope); err != nil {
			return nil, nil, err
		}
	}
	all, err := s.Projects(ctx, a, "mine", "")
	if err != nil {
		return nil, nil, err
	}
	ids, keys := []uuid.UUID{}, []string{}
	for _, v := range all {
		if domain.ParseRole(v.Role) >= domain.RoleMaintainer && a.allows(p.scope, &v.ID) {
			ids, keys = append(ids, v.ID), append(keys, v.Key)
		}
	}
	return ids, keys, nil
}

func (s *Service) Triage(ctx context.Context, a *Actor, key string, f Filter) (TriageQueue, error) {
	out := TriageQueue{Items: []Card{}}
	ids, keys, err := s.decides(ctx, a, key, ReadTriage)
	if err != nil || len(ids) == 0 {
		return out, err
	}
	f.Projects, f.view, f.scope = keys, "triage", ScopeTriageRead
	if len(f.Intake) == 0 {
		f.Intake = []string{domain.IntakePending}
	}
	f.State = "all"
	if f.Limit == 0 {
		f.Limit = 50
	}
	if f.Sort == "" {
		f.Sort = "created"
	}
	page, err := s.cards(ctx, a, f, nil)
	if err != nil {
		return out, err
	}
	out.Items, out.Next = page.Items, page.Next
	if out.Held, err = s.q.ListHeld(ctx, ids); err != nil {
		return out, translate(err)
	}
	out.Complaints, err = s.q.ListComplaints(ctx, ids)
	return out, translate(err)
}
