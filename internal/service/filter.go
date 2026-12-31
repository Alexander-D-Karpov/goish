package service

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
)

// Filter is the only language of issue selections: URL, saved views, REST and MCP share it.
type Filter struct {
	Search     string
	Projects   []string
	Statuses   []string
	Groups     []string
	Types      []string
	Intake     []string
	Author     string
	Assignees  []string
	Labels     []string
	AllLabels  bool
	Priorities []string
	Severities []string
	MinHours   int
	MaxHours   int
	Blocked    string
	Analysis   []string
	Due        string
	Since      string
	Until      string
	State      string
	Release    string
	Parent     string
	Under      string
	Slice      string
	Sort       string
	Cursor     string
	Limit      int

	view     string
	scope    string
	inside   *uuid.UUID
	internal bool
}

var (
	Slices = []string{"today", "unassigned", "review", "stale", "reply"}
	Sorts  = []string{"manual", "priority", "due", "created", "activity", "relevance"}
)

// ParseFilter reads a query string and drops values it does not know.
func ParseFilter(query string) Filter {
	v, _ := url.ParseQuery(strings.TrimPrefix(query, "?"))
	return FilterFrom(v)
}

func FilterFrom(v url.Values) Filter {
	list := func(name string, allowed []string) []string {
		var out []string
		for _, raw := range v[name] {
			for _, one := range strings.Split(raw, ",") {
				if one = strings.TrimSpace(one); one != "" && (allowed == nil || domain.In(allowed, one)) && !slices.Contains(out, one) && len(out) < 50 {
					out = append(out, one)
				}
			}
		}
		return out
	}
	pick := func(name string, allowed ...string) string {
		if s := v.Get(name); domain.In(allowed, s) {
			return s
		}
		return ""
	}
	number := func(name string) int { n, _ := strconv.Atoi(v.Get(name)); return max(0, min(n, 10000)) }
	return Filter{
		Search: strings.TrimSpace(domain.Shorten(v.Get("q"), 200)), Projects: list("project", nil), Statuses: list("status", nil), Groups: list("group", domain.Groups), Types: list("type", domain.Types),
		Intake: list("intake", []string{"pending", "accepted", "rejected"}), Author: v.Get("author"), Assignees: list("assignee", nil), Labels: list("label", nil), AllLabels: v.Get("all_labels") == "1",
		Priorities: list("priority", domain.Priorities), Severities: list("severity", domain.Severities), MinHours: number("min_hours"), MaxHours: number("max_hours"), Blocked: pick("blocked", "yes", "no"),
		Analysis: list("analysis", []string{"queued", "running", "ready", "needs_review", "retry_wait", "paused", "failed", "needs_approval", "skipped"}), Due: pick("due", "overdue", "today", "week", "none"),
		Since: v.Get("since"), Until: v.Get("until"), State: pick("state", "open", "closed", "all"), Release: v.Get("release"), Parent: v.Get("parent"), Under: v.Get("under"),
		Slice: pick("slice", Slices...), Sort: pick("sort", Sorts...), Cursor: v.Get("cursor"), Limit: number("limit"),
	}
}

// Values is the canonical form of a filter without the page position.
func (f Filter) Values() url.Values {
	v := url.Values{}
	one := func(name, value string) {
		if value != "" {
			v.Set(name, value)
		}
	}
	many := func(name string, values []string) {
		if len(values) > 0 {
			v.Set(name, strings.Join(values, ","))
		}
	}
	one("q", f.Search)
	many("project", f.Projects)
	many("status", f.Statuses)
	many("group", f.Groups)
	many("type", f.Types)
	many("intake", f.Intake)
	one("author", f.Author)
	many("assignee", f.Assignees)
	many("label", f.Labels)
	if f.AllLabels {
		v.Set("all_labels", "1")
	}
	many("priority", f.Priorities)
	many("severity", f.Severities)
	if f.MinHours > 0 {
		v.Set("min_hours", strconv.Itoa(f.MinHours))
	}
	if f.MaxHours > 0 {
		v.Set("max_hours", strconv.Itoa(f.MaxHours))
	}
	one("blocked", f.Blocked)
	many("analysis", f.Analysis)
	one("due", f.Due)
	one("since", f.Since)
	one("until", f.Until)
	one("state", f.State)
	one("release", f.Release)
	one("parent", f.Parent)
	one("under", f.Under)
	one("slice", f.Slice)
	one("sort", f.Sort)
	return v
}

func (f Filter) Encode() string { return f.Values().Encode() }

// Active tells whether anything narrows the selection, so pages can offer a reset.
func (f Filter) Active() bool {
	f.Projects, f.Sort = nil, ""
	return f.Encode() != ""
}

type query struct {
	where []string
	args  []any
}

func (q *query) arg(v any) string {
	q.args = append(q.args, v)
	return "$" + strconv.Itoa(len(q.args))
}

func (q *query) and(cond string) { q.where = append(q.where, cond) }

const textMatch = `(%[1]s @@ websearch_to_tsquery('russian', %[2]s) or %[1]s @@ websearch_to_tsquery('english', %[2]s) or %[1]s @@ websearch_to_tsquery('simple', %[2]s))`

// textIDs asks every index on its own; "or" over them would read the whole table.
func textIDs(arg string) string {
	return fmt.Sprintf(`select x.id from issues x where x.search @@ (websearch_to_tsquery('russian', %[1]s) || websearch_to_tsquery('english', %[1]s) || websearch_to_tsquery('simple', %[1]s))
		union all select x.id from issues x where length(%[1]s) > 2 and x.title ilike '%%' || %[1]s || '%%'
		union all select x.id from issues x join projects k on k.id = x.project_id where k.key || '-' || x.number = upper(%[1]s) and x.number = nullif(substring(%[1]s from '-([0-9]{1,8})$'), '')::int`, arg)
}

// apply adds conditions; the first argument of every query is the reader.
func (f Filter) apply(q *query, now time.Time) error {
	const me = "$1::uuid"
	if f.Search != "" {
		s := q.arg(f.Search)
		q.and("i.id in (" + textIDs(s) + ")")
	}
	list := func(column string, values []string) {
		if len(values) > 0 {
			q.and(column + " = any (" + q.arg(values) + ")")
		}
	}
	upper := make([]string, len(f.Projects))
	for n, p := range f.Projects {
		upper[n] = strings.ToUpper(p)
	}
	list("p.key", upper)
	if len(f.Statuses) == 1 && uuid.Validate(f.Statuses[0]) == nil {
		q.and("i.status_id = " + q.arg(uuid.MustParse(f.Statuses[0])))
	} else {
		list("s.id::text", f.Statuses)
	}
	list("s.grp", f.Groups)
	list("i.type", f.Types)
	list("i.intake", f.Intake)
	list("i.priority", f.Priorities)
	list("i.severity", f.Severities)
	list("i.analysis_state", f.Analysis)
	if len(f.Intake) == 0 {
		q.and("i.intake = 'accepted'")
	}
	if len(f.Analysis) > 0 {
		q.and("(p.owner_id = " + me + " or exists (select 1 from members m where m.project_id = p.id and m.user_id = " + me + " and m.role = 'maintainer'))")
	}
	person := func(column, login string) string {
		switch login {
		case "me":
			return column + " = " + me
		case "none":
			return column + " is null"
		}
		return column + " = (select u.id from users u where lower(u.login) = lower(" + q.arg(login) + ") order by u.created_at limit 1)"
	}
	if f.Author != "" {
		q.and(person("i.author_id", f.Author))
	}
	if len(f.Assignees) > 0 {
		var any []string
		for _, l := range f.Assignees {
			any = append(any, person("i.assignee_id", l))
		}
		q.and("(" + strings.Join(any, " or ") + ")")
	}
	if len(f.Labels) > 0 {
		n := 1
		if f.AllLabels {
			n = len(f.Labels)
		}
		q.and("(select count(*) from issue_labels il join labels l on l.id = il.label_id where il.issue_id = i.id and (l.id::text = any (" + q.arg(f.Labels) + ") or lower(l.name) = any (" + q.arg(lower(f.Labels)) + "))) >= " + q.arg(n))
	}
	if f.MinHours > 0 {
		q.and("i.est_likely >= " + q.arg(f.MinHours*60))
	}
	if f.MaxHours > 0 {
		q.and("i.est_likely <= " + q.arg(f.MaxHours*60))
	}
	blocked := "exists (select 1 from issue_links l join issues b on b.id = l.from_id where l.kind = 'blocks' and l.to_id = i.id and b.closed_at is null and b.hidden_at is null)"
	switch f.Blocked {
	case "yes":
		q.and(blocked)
	case "no":
		q.and("not " + blocked)
	}
	today := ""
	if domain.In([]string{"overdue", "today", "week"}, f.Due) || f.Slice == "today" {
		today = "(" + q.arg(now) + "::timestamptz at time zone p.tz)::date"
	}
	switch f.Due {
	case "overdue":
		q.and("i.due_on < " + today)
	case "today":
		q.and("i.due_on = " + today)
	case "week":
		q.and("i.due_on between " + today + " and " + today + " + 7")
	case "none":
		q.and("i.due_on is null")
	}
	for _, d := range []struct{ value, field, cond string }{{f.Since, "since", "i.last_activity_at >= %s::date"}, {f.Until, "until", "i.last_activity_at < %s::date + 1"}} {
		if t, err := domain.ParseDate(d.field, d.value); err != nil {
			return err
		} else if t != nil {
			q.and(fmt.Sprintf(d.cond, q.arg(d.value)))
		}
	}
	for _, r := range []struct{ value, field, cond string }{
		{f.Release, "release", "i.release_id = %s"},
		{f.Parent, "parent", "i.parent_id = %s"},
		{f.Under, "under", "i.id in (with recursive t (id) as (select c.id from issues c where c.parent_id = %s union all select c.id from issues c join t on c.parent_id = t.id) select id from t)"},
	} {
		if r.value == "" {
			continue
		}
		if r.value == "none" && r.field != "under" {
			q.and(strings.Replace(r.cond, "= %s", "is null", 1))
			continue
		}
		id, err := uuid.Parse(r.value)
		if err != nil {
			return domain.Invalid(r.field, "Not found or not available")
		}
		q.and(fmt.Sprintf(r.cond, q.arg(id)))
	}
	state := f.State
	switch f.Slice {
	case "today":
		q.and("i.due_on <= " + today + " and i.assignee_id = " + me)
	case "unassigned":
		q.and("i.assignee_id is null")
	case "review":
		q.and("s.grp in ('review', 'testing')")
	case "stale":
		q.and("i.last_activity_at < " + q.arg(now.Add(-7*24*time.Hour)))
	case "reply":
		state = "all"
		q.and("((i.author_id = " + me + " and i.needs_reply) or exists (select 1 from notifications n where n.user_id = " + me + " and n.issue_id = i.id and n.kind = 'mention' and n.read_at is null))")
	}
	switch state {
	case "all":
	case "closed":
		q.and("i.closed_at is not null")
	default:
		if len(f.Groups) == 0 && len(f.Statuses) == 0 && len(f.Intake) == 0 {
			q.and("i.closed_at is null")
		}
	}
	return nil
}

func lower(in []string) []string {
	out := make([]string, len(in))
	for n, s := range in {
		out[n] = strings.ToLower(s)
	}
	return out
}

type sortKey struct{ expr, typ string }

const (
	priorityKey = `array_position(array['urgent', 'high', 'normal', 'low', 'none'], i.priority)`
	dueKey      = `coalesce(i.due_on, 'infinity'::date)`
	planKey     = `coalesce(r.rank, 9223372036854775807)`
	// personalOrder puts hand-placed cards first, then priority, due date and key.
	personalOrder = planKey + ", " + priorityKey + ", " + dueKey + ", p.key, i.number"
)

// newestFirst sorts go down on every key, which matches the index on activity.
func (f Filter) newestFirst() bool {
	keys := f.order(&query{})
	return keys[0].typ == "timestamptz"
}

func (f Filter) order(q *query) []sortKey {
	switch f.Sort {
	case "priority":
		return []sortKey{{priorityKey, "int"}, {dueKey, "date"}}
	case "due":
		return []sortKey{{dueKey, "date"}, {priorityKey, "int"}}
	case "created":
		return []sortKey{{"i.created_at", "timestamptz"}}
	case "relevance":
		if f.Search != "" {
			s := q.arg(f.Search)
			return []sortKey{{fmt.Sprintf("case when p.key || '-' || i.number = upper(%[1]s) then -100 else -greatest(ts_rank(i.search, websearch_to_tsquery('russian', %[1]s)), ts_rank(i.search, websearch_to_tsquery('english', %[1]s)), ts_rank(i.search, websearch_to_tsquery('simple', %[1]s)))::float8 end", s), "float8"}}
		}
	case "rank":
		return []sortKey{{"i.rank", "bigint"}}
	case "manual":
		return []sortKey{{"s.position", "int"}, {"i.rank", "bigint"}}
	case "personal":
		return []sortKey{{planKey, "bigint"}, {priorityKey, "int"}, {dueKey, "date"}, {"p.key", "text"}, {"i.number", "int"}}
	}
	return []sortKey{{"i.last_activity_at", "timestamptz"}}
}

type cursor struct {
	Print string   `json:"p"`
	Keys  []string `json:"k"`
}

// print ties a cursor to the filter, the order and the person who received it.
func (f Filter) print(a *Actor) string {
	who := ""
	if a.User != nil {
		who = a.subject()
	}
	sum := sha256.Sum256([]byte(f.Encode() + "\n" + f.view + "\n" + f.Sort + "\n" + who))
	return base64.RawURLEncoding.EncodeToString(sum[:9])
}

func (f Filter) encodeCursor(a *Actor, keys []string) string {
	b, _ := json.Marshal(cursor{f.print(a), keys})
	return base64.RawURLEncoding.EncodeToString(b)
}

func (f Filter) decodeCursor(a *Actor, want int) ([]string, error) {
	var c cursor
	b, err := base64.RawURLEncoding.DecodeString(f.Cursor)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Print != f.print(a) || len(c.Keys) != want {
		return nil, domain.Invalid("cursor", "Start from the first page")
	}
	return c.Keys, nil
}

// after skips everything up to the row the cursor points at.
func (f Filter) after(a *Actor, q *query, keys []sortKey, down bool) error {
	at, err := f.decodeCursor(a, len(keys))
	if err != nil {
		return err
	}
	exprs, vals, sign := make([]string, len(keys)), make([]string, len(keys)), " > "
	if down {
		sign = " < "
	}
	for n, k := range keys {
		exprs[n], vals[n] = k.expr, q.arg(at[n])+"::text::"+k.typ
	}
	q.and("(" + strings.Join(exprs, ", ") + ")" + sign + "(" + strings.Join(vals, ", ") + ")")
	return nil
}
