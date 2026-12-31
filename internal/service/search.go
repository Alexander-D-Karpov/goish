package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type Resolution struct {
	State string          `json:"state" jsonschema:"resolved, ambiguous or not_found"`
	Items []ResolvedIssue `json:"items"`
}

type ResolvedIssue struct {
	ID      uuid.UUID `json:"id"`
	Key     string    `json:"key"`
	Title   string    `json:"title"`
	URL     string    `json:"url"`
	Project string    `json:"project"`
	Status  string    `json:"status,omitempty"`
}

// Resolve understands a key, a link, "#12", "12" and an optional project.
func (s *Service) Resolve(ctx context.Context, a *Actor, text, project string) (Resolution, error) {
	none := Resolution{State: "not_found", Items: []ResolvedIssue{}}
	r, ok := domain.ParseRef(text, s.opt.BaseURL)
	if !ok {
		return none, nil
	}
	if r.Project == "" {
		r.Project = strings.ToUpper(project)
	}
	if r.Project != "" {
		c, err := s.Card(ctx, a, r.String())
		if err != nil {
			if domain.AsError(err).Status == 500 {
				return none, err
			}
			return none, nil
		}
		return Resolution{"resolved", []ResolvedIssue{{c.ID, c.Key(), c.Title, s.opt.BaseURL + "/i/" + c.Key(), c.ProjectName, c.Status}}}, nil
	}
	rows, err := s.q.ResolveNumber(ctx, r.Number, a.ID(), a.reach(ScopeIssuesRead))
	if err != nil || len(rows) == 0 {
		return none, translate(err)
	}
	out := Resolution{State: "ambiguous"}
	if len(rows) == 1 {
		out.State = "resolved"
	}
	for _, i := range rows {
		key := refOf(i.Key, i.Number)
		out.Items = append(out.Items, ResolvedIssue{i.ID, key, i.Title, s.opt.BaseURL + "/i/" + key, i.ProjectName, i.Status})
	}
	return out, nil
}

// ResolveRefs maps keys in a text to titles the reader may see.
func (s *Service) ResolveRefs(ctx context.Context, a *Actor, refs []domain.Ref) (map[string]db.ResolveRefsRow, error) {
	out := map[string]db.ResolveRefsRow{}
	if len(refs) == 0 {
		return out, nil
	}
	var keys, projects []string
	for _, r := range refs {
		keys, projects = append(keys, r.String()), append(projects, r.Project)
	}
	rows, err := s.q.ResolveRefs(ctx, a.ID(), a.reach(ScopeIssuesRead), keys, projects)
	for _, r := range rows {
		out[refOf(r.Key, r.Number)] = r
	}
	return out, translate(err)
}

type Hit struct {
	Kind    string    `json:"kind"`
	ID      uuid.UUID `json:"id"`
	Issue   string    `json:"issue,omitempty"`
	Title   string    `json:"title"`
	Snippet string    `json:"snippet"`
	Hue     string    `json:"-"`
	Closed  bool      `json:"closed"`
	Status  string    `json:"status,omitempty"`
	Group   string    `json:"group,omitempty"`
}

type SearchResult struct {
	Exact    []ResolvedIssue `json:"exact"`
	Projects []ProjectView   `json:"projects"`
	Issues   []Hit           `json:"issues"`
	Comments []Hit           `json:"comments"`
	Checks   []Hit           `json:"checklists"`
	Ideas    []Hit           `json:"ideas"`
	Releases []Hit           `json:"releases"`
	Commits  []Hit           `json:"commits"`
}

func (r SearchResult) Empty() bool {
	return len(r.Exact)+len(r.Projects)+len(r.Issues)+len(r.Comments)+len(r.Checks)+len(r.Ideas)+len(r.Releases)+len(r.Commits) == 0
}

const snippetOptions = `'MaxFragments=1, MaxWords=24, MinWords=8, StartSel=' || chr(2) || ', StopSel=' || chr(3)`

// Search looks everywhere the reader may look; every part repeats the same access rule.
func (s *Service) Search(ctx context.Context, a *Actor, text, project string, archived bool) (SearchResult, error) {
	out := SearchResult{Exact: []ResolvedIssue{}, Projects: []ProjectView{}, Issues: []Hit{}, Comments: []Hit{}, Checks: []Hit{}, Ideas: []Hit{}, Releases: []Hit{}, Commits: []Hit{}}
	text = domain.Shorten(text, 200)
	if text == "" {
		return out, nil
	}
	exact, err := s.Resolve(ctx, a, text, project)
	if err != nil {
		return out, err
	}
	out.Exact = exact.Items
	if project == "" {
		if out.Projects, err = s.Projects(ctx, a, "", text); err != nil {
			return out, err
		}
		out.Projects = out.Projects[:min(len(out.Projects), 5)]
	}
	open := "p.id in (select visible_projects($1, $2::uuid[])) and ($4 = '' or p.key = $4) and ($5 or p.archived_at is null)"
	args := []any{a.ID(), a.reach(ScopeIssuesRead), text, strings.ToUpper(project), archived}
	query := "(websearch_to_tsquery('russian', $3) || websearch_to_tsquery('english', $3) || websearch_to_tsquery('simple', $3))"
	snippet := func(column string) string {
		return `ts_headline('russian', ` + column + `, ` + query + `, ` + snippetOptions + `)`
	}
	issue := `p.key || '-' || i.number as issue, i.title, `
	state := `p.hue, i.closed_at is not null as closed, coalesce(s.name, '') as status, coalesce(s.grp, '') as "group" `
	for _, part := range []struct {
		to  *[]Hit
		sql string
	}{
		// Common words match thousands of rows, so only the freshest candidates are ranked.
		{&out.Issues, `with near as ((select x.id from issues x where x.search @@ ` + query + ` and x.hidden_at is null and x.project_id in (select visible_projects($1, $2::uuid[])) order by x.last_activity_at desc limit 500) union (select x.id from issues x where length($3) > 2 and x.title ilike '%' || $3 || '%' and x.hidden_at is null and x.project_id in (select visible_projects($1, $2::uuid[])) order by x.last_activity_at desc limit 300)),
			found as (select i.id, ts_rank(i.search, ` + query + `) + case when i.title ilike '%' || $3 || '%' then 1 else 0 end as rank
			from near join issues i on i.id = near.id join projects p on p.id = i.project_id where ` + open + ` and i.hidden_at is null order by rank desc, i.id limit 30)
			select 'issue' as kind, i.id, ` + issue + snippet("left(i.body, 20000)") + ` as snippet, ` + state + `from found f join issues i on i.id = f.id join projects p on p.id = i.project_id left join project_statuses s on s.id = i.status_id order by f.rank desc, i.id`},
		{&out.Comments, `with found as materialized (select c.id, c.issue_id, c.created_at from comments c join issues i on i.id = c.issue_id join projects p on p.id = i.project_id where ` + open + ` and i.hidden_at is null and c.hidden_at is null and c.search @@ ` + query + ` limit 5000),
			shown as (select id, created_at, issue_id as issue from found order by created_at desc limit 20)
			select 'comment' as kind, c.id, ` + issue + snippet("c.body") + ` as snippet, ` + state + `from shown join comments c on c.id = shown.id join issues i on i.id = shown.issue join projects p on p.id = i.project_id left join project_statuses s on s.id = i.status_id order by shown.created_at desc`},
		{&out.Checks, `select 'checklist' as kind, c.id, ` + issue + `c.text as snippet, ` + state + `from checklist_items c join issues i on i.id = c.issue_id join projects p on p.id = i.project_id left join project_statuses s on s.id = i.status_id
			where ` + open + ` and i.hidden_at is null and c.deleted_at is null and c.search @@ ` + query + ` order by c.created_at desc limit 20`},
		{&out.Releases, `select 'release' as kind, r.id, p.key as issue, r.name as title, left(r.goal, 200) as snippet, p.hue, r.state = 'released' as closed, r.state as status, '' as "group" from releases r join projects p on p.id = r.project_id
			where ` + open + ` and (r.name ilike '%' || $3 || '%' or r.goal ilike '%' || $3 || '%') order by r.created_at desc limit 10`},
	} {
		if *part.to, err = many[Hit](ctx, s.pool, part.sql, args...); err != nil {
			return out, err
		}
	}
	if err := s.searchPrivate(ctx, a, text, project, &out); err != nil {
		return out, err
	}
	return out, nil
}

// searchPrivate adds commits the reader may open and the reader's own ideas.
func (s *Service) searchPrivate(ctx context.Context, a *Actor, text, project string, out *SearchResult) (err error) {
	if a.User == nil {
		return nil
	}
	if a.allows(ScopeIdeasRead, nil) && project == "" {
		if out.Ideas, err = many[Hit](ctx, s.pool, `select 'idea' as kind, i.id, '' as issue, i.title, left(i.body, 160) as snippet, '' as hue, i.state = 'archived' as closed, i.state as status, '' as "group" from ideas i
			where i.owner_id = $1 and i.deleted_at is null and (`+fmt.Sprintf(textMatch, "i.search", "$2")+` or i.title ilike '%' || $2 || '%') order by i.created_at desc limit 10`, a.User.ID, text); err != nil {
			return err
		}
	}
	if len(text) >= 7 && len(text) <= 40 && strings.Trim(strings.ToLower(text), "0123456789abcdef") == "" {
		out.Commits, err = many[Hit](ctx, s.pool, `select distinct 'commit' as kind, i.id, p.key || '-' || i.number as issue, c.title, left(c.sha, 12) as snippet, p.hue, i.closed_at is not null as closed, '' as status, '' as "group"
			from issue_commits c join repositories r on r.id = c.repository_id join issues i on i.id = c.issue_id join projects p on p.id = i.project_id left join members m on m.project_id = p.id and m.user_id = $1
			where p.id in (select visible_projects($1, $2::uuid[])) and i.hidden_at is null and c.sha like lower($3) || '%' and (not r.private or p.owner_id = $1 or (m.user_id is not null and $1 = any (r.audience))) limit 10`, a.User.ID, a.reach(ScopeIssuesRead), text)
	}
	return err
}

type Similar struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Closed bool   `json:"closed"`
	URL    string `json:"url"`
}

// SimilarIssues helps an author to notice an existing report before sending a new one.
func (s *Service) SimilarIssues(ctx context.Context, a *Actor, key, text string) ([]Similar, error) {
	x, err := s.Allowed(ctx, a, key, ReadIssues)
	if err != nil {
		return nil, err
	}
	rows, err := s.candidates(ctx, a.ID(), []uuid.UUID{x.Project.ID}, uuid.Nil, text, 5)
	out := make([]Similar, 0, len(rows))
	for _, r := range rows {
		k := refOf(r.Project, r.Number)
		out = append(out, Similar{k, r.Title, r.Status, r.ClosedAt != nil, s.opt.BaseURL + "/i/" + k})
	}
	return out, err
}

// anyWord builds an "or" query, so one shared word is enough to become a candidate.
func anyWord(text string) string {
	var words []string
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !(r == '_' || r == '-' || r == '.' || isWordRune(r)) }) {
		if w = strings.Trim(w, "-._"); len([]rune(w)) >= 3 && len(words) < 40 {
			words = append(words, strconv.Quote(w))
		}
	}
	return strings.Join(words, " or ")
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
