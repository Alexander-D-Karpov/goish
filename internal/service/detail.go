package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type CommentView struct {
	ID        uuid.UUID  `json:"id"`
	AuthorID  uuid.UUID  `json:"author_id"`
	Author    string     `json:"author"`
	Name      string     `json:"author_name"`
	Body      string     `json:"body"`
	Kind      string     `json:"kind"`
	Client    string     `json:"client,omitempty"`
	Version   int64      `json:"version"`
	Hidden    bool       `json:"hidden,omitempty"`
	Files     []FileView `json:"files,omitempty" db:"-"`
	CreatedAt time.Time  `json:"created_at"`
	EditedAt  *time.Time `json:"edited_at"`
}

func (s *Service) Comments(ctx context.Context, a *Actor, ref string, after time.Time, limit int) ([]CommentView, error) {
	i, x, err := s.readable(ctx, a, ref, ReadIssues)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	out, err := many[CommentView](ctx, s.pool, `select c.id, c.author_id, u.login as author, u.name, case when c.hidden_at is null or $4 then c.body else '' end as body, c.kind, c.client, c.version,
		c.hidden_at is not null as hidden, c.created_at, c.edited_at from comments c join users u on u.id = c.author_id where c.issue_id = $1 and c.created_at > $2 order by c.created_at limit $3`, i.ID, after, limit, x.Role >= domain.RoleMaintainer)
	if err != nil {
		return nil, err
	}
	files, err := s.q.CommentFiles(ctx, i.ID)
	if err != nil {
		return nil, translate(err)
	}
	for n := range out {
		for _, f := range files {
			if *f.CommentID == out[n].ID {
				out[n].Files = append(out[n].Files, fileView(f))
			}
		}
	}
	return out, nil
}

// Comment finds the issue of a comment for live updates and search results.
func (s *Service) Comment(ctx context.Context, a *Actor, id uuid.UUID) (CommentView, string, error) {
	c, err := s.q.GetComment(ctx, id)
	if err != nil {
		return CommentView{}, "", translate(err)
	}
	all, err := s.Comments(ctx, a, c.IssueID.String(), c.CreatedAt.Add(-time.Microsecond), 1)
	if err != nil || len(all) == 0 {
		return CommentView{}, "", cmpErr(err, domain.ErrNotFound)
	}
	return all[0], c.IssueID.String(), nil
}

type ActivityView struct {
	ID        int64           `json:"id"`
	Actor     string          `json:"actor"`
	ActorName string          `json:"actor_name"`
	ActorID   *uuid.UUID      `json:"-"`
	Source    string          `json:"source"`
	Client    string          `json:"client,omitempty"`
	Kind      string          `json:"kind"`
	Data      json.RawMessage `json:"data"`
	CreatedAt time.Time       `json:"created_at"`
	Issue     string          `json:"issue,omitempty"`
	Title     string          `json:"title,omitempty"`
}

func (v ActivityView) Get(name string) any { return decode[map[string]any](v.Data)[name] }

const activityColumns = `x.id, coalesce(u.login, '') as actor, coalesce(u.name, '') as actor_name, x.actor_id, x.source, x.client, x.kind, x.data, x.created_at, `

func (s *Service) Activity(ctx context.Context, a *Actor, ref string, before int64, limit int) ([]ActivityView, error) {
	i, _, err := s.readable(ctx, a, ref, ReadIssues)
	if err != nil {
		return nil, err
	}
	rows, err := many[ActivityView](ctx, s.pool, `select `+activityColumns+`'' as issue, '' as title from activity x left join users u on u.id = x.actor_id where x.issue_id = $1 and ($2 = 0 or x.id < $2) order by x.id desc limit $3`, i.ID, before, page(limit))
	if err != nil {
		return nil, err
	}
	return rows, s.explain(ctx, a, rows)
}

func page(limit int) int {
	if limit <= 0 || limit > 100 {
		return 30
	}
	return limit
}

// explain replaces stored IDs with names the reader may see and drops the rest.
func (s *Service) explain(ctx context.Context, a *Actor, rows []ActivityView) error {
	for n := range rows {
		data := decode[map[string]any](rows[n].Data)
		for _, field := range []string{"duplicate_of", "by", "child"} {
			if id, ok := data[field].(string); ok {
				data[field] = s.keyFor(ctx, a, id)
			}
		}
		if strings.HasSuffix(rows[n].Kind, "linked") || rows[n].Kind == "parent" {
			for _, side := range []string{"from", "to"} {
				if id, ok := data[side].(string); ok {
					data[side] = s.keyFor(ctx, a, id)
				}
			}
			if rows[n].Kind != "parent" && (data["from"] == "" || data["to"] == "") {
				data["from"], data["to"] = "", ""
			}
		}
		people := map[string]any{"assignee": data["assignee"], "was_assignee": data["was_assignee"]}
		for field, v := range people {
			if id, err := uuid.Parse(asString(v)); err == nil {
				if u, err := s.q.GetUser(ctx, id); err == nil {
					data[field] = u.Login
				}
			}
		}
		if f, ok := data["fields"].(map[string]any); ok {
			delete(f, "assignee")
			delete(f, "release")
		}
		delete(data, "mentioned")
		rows[n].Data = raw(data)
	}
	return nil
}

func asString(v any) string { s, _ := v.(string); return s }

func (s *Service) keyFor(ctx context.Context, a *Actor, id string) string {
	i, x, err := s.readable(ctx, a, id, ReadIssues)
	if err != nil {
		return ""
	}
	return refOf(x.Project.Key, i.Number)
}

// ProjectActivity is the feed on the overview page of a project.
func (s *Service) ProjectActivity(ctx context.Context, a *Actor, key string, limit int) ([]ActivityView, error) {
	x, err := s.Allowed(ctx, a, key, ReadIssues)
	if err != nil {
		return nil, err
	}
	rows, err := many[ActivityView](ctx, s.pool, `select `+activityColumns+`p.key || '-' || i.number as issue, i.title from activity x join issues i on i.id = x.issue_id join projects p on p.id = i.project_id left join users u on u.id = x.actor_id
		where x.project_id = $1 and i.hidden_at is null and ($3 or i.intake = 'accepted') and x.kind not in ('checklist', 'unlocked', 'comment_edited', 'hidden', 'restored', 'comment_hidden') order by x.id desc limit $2`, x.Project.ID, page(limit), x.Member)
	if err != nil {
		return nil, err
	}
	return rows, s.explain(ctx, a, rows)
}

type ChecklistView struct {
	ID      uuid.UUID  `json:"id"`
	Text    string     `json:"text"`
	Done    bool       `json:"done"`
	Source  string     `json:"source"`
	Child   string     `json:"child,omitempty"`
	ChildID *uuid.UUID `json:"-"`
	Version int64      `json:"version"`
}

type LinkView struct {
	ID       uuid.UUID `json:"id"`
	Relation string    `json:"relation"`
	Key      string    `json:"key"`
	Title    string    `json:"title"`
	Status   string    `json:"status"`
	Hue      string    `json:"-"`
	Closed   bool      `json:"closed"`
	Reason   string    `json:"reason,omitempty"`
	Source   string    `json:"source"`
}

type CommitView struct {
	SHA         string    `json:"sha"`
	Title       string    `json:"title"`
	Author      string    `json:"author"`
	URL         string    `json:"url"`
	Hosts       []string  `json:"hosts"`
	CommittedAt time.Time `json:"committed_at"`
}

type PullView struct {
	Provider string `json:"provider"`
	Number   int32  `json:"number"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	State    string `json:"state"`
	Checks   string `json:"checks"`
	Author   string `json:"author"`
}

type Detail struct {
	Card
	Rest
}

// Rest is the part of an issue that lists do not load.
type Rest struct {
	ActualMinutes  *int32                        `json:"actual_minutes,omitempty"`
	Comparison     *Comparison                   `json:"estimate_comparison,omitempty"`
	Body           string                        `json:"body"`
	SourceText     string                        `json:"source_text,omitempty"`
	ResolutionNote string                        `json:"resolution_note,omitempty"`
	DuplicateOf    string                        `json:"duplicate_of,omitempty"`
	EstReason      string                        `json:"-"`
	Checklist      []ChecklistView               `json:"checklist"`
	Links          []LinkView                    `json:"links"`
	Backlinks      []LinkView                    `json:"mentioned_in"`
	Files          []FileView                    `json:"files"`
	Commits        []CommitView                  `json:"commits,omitempty"`
	Pulls          []PullView                    `json:"pull_requests,omitempty"`
	Criteria       []CriterionRef                `json:"criteria,omitempty"`
	Epic           *EpicInput                    `json:"epic,omitempty"`
	Ancestors      []LinkView                    `json:"ancestors,omitempty"`
	Actions        []string                      `json:"allowed_actions"`
	Following      bool                          `json:"following"`
	Favorite       bool                          `json:"favorite"`
	Report         map[string]string             `json:"report,omitempty"`
	Fields         map[string]db.FieldProvenance `json:"-"`
	Access         Access                        `json:"-"`
	IsAuthor       bool                          `json:"-"`
}

func (d Detail) MarshalJSON() ([]byte, error) {
	card, err := json.Marshal(d.Card)
	if err != nil {
		return nil, err
	}
	rest, err := json.Marshal(d.Rest)
	if err != nil {
		return nil, err
	}
	return append(append(card[:len(card)-1], ','), rest[1:]...), nil
}

func (s *Service) Issue(ctx context.Context, a *Actor, ref string) (Detail, error) {
	i, x, err := s.readable(ctx, a, ref, ReadIssues)
	if err != nil {
		return Detail{}, err
	}
	card, err := s.Card(ctx, a, i.ID.String())
	if err != nil {
		return Detail{}, err
	}
	d := Detail{Card: card, Rest: Rest{Body: i.Body, ResolutionNote: i.ResolutionNote, EstReason: i.EstReason, Access: x, IsAuthor: a.User != nil && a.User.ID == i.AuthorID, Actions: []string{},
		Checklist: []ChecklistView{}, Links: []LinkView{}, Backlinks: []LinkView{}, Files: []FileView{}, Fields: map[string]db.FieldProvenance{}}}
	if err := s.loadActual(ctx, &d); err != nil {
		return d, err
	}
	if d.Estimate != nil {
		d.Estimate.Reason = i.EstReason
	}
	if i.SourceText != i.Body {
		d.SourceText = i.SourceText
	}
	if len(i.Report) > 0 {
		var form struct {
			Fields map[string]string `json:"fields"`
		}
		if json.Unmarshal(i.Report, &form) == nil {
			d.Report = form.Fields
		}
	}
	if i.DuplicateOf != nil {
		d.DuplicateOf = s.keyFor(ctx, a, i.DuplicateOf.String())
	}
	for _, act := range []struct {
		name string
		perm Perm
	}{{"comment", Comment}, {"edit", EditIssue}, {"move", MoveIssue}, {"claim", ClaimIssue}, {"set_priority", PrioritizeIssue}, {"set_estimate", EstimateIssue}, {"triage", Triage}, {"analyse", RunAnalysis}} {
		if x.Can(act.perm) {
			d.Actions = append(d.Actions, act.name)
		}
	}
	for _, load := range []func(context.Context, *Actor, db.Issue, *Detail) error{s.loadContent, s.loadRelations, s.loadCode, s.loadMine} {
		if err := load(ctx, a, i, &d); err != nil {
			return d, translate(err)
		}
	}
	return d, nil
}

func (s *Service) loadContent(ctx context.Context, _ *Actor, i db.Issue, d *Detail) error {
	items, err := s.q.Checklist(ctx, i.ID)
	if err != nil {
		return err
	}
	for _, c := range items {
		v := ChecklistView{ID: c.ID, Text: c.Text, Done: c.Done, Source: c.Source, Version: c.Version, ChildID: c.ChildID}
		if c.ChildID != nil && c.ChildNumber != nil {
			v.Child, v.Done = refOf(d.Project, *c.ChildNumber), c.ChildClosed != nil
		}
		d.Checklist = append(d.Checklist, v)
	}
	files, err := s.q.IssueFiles(ctx, &i.ID)
	if err != nil {
		return err
	}
	for _, f := range files {
		d.Files = append(d.Files, fileView(f))
	}
	fields, err := s.q.Provenance(ctx, i.ID)
	if err != nil {
		return err
	}
	for _, f := range fields {
		d.Fields[f.Field] = f
	}
	if i.Type != domain.TypeEpic && i.Type != domain.TypeStory {
		return nil
	}
	criteria, err := s.q.Criteria(ctx, i.ID)
	if err != nil {
		return err
	}
	for _, c := range criteria {
		d.Criteria = append(d.Criteria, CriterionRef{c.ID, c.Text, c.Result, c.Version, i.ProjectID})
	}
	if i.Type == domain.TypeEpic {
		d.Epic = &EpicInput{}
		if e, err := s.q.GetEpic(ctx, i.ID); err == nil {
			d.Epic = &EpicInput{e.Goal, e.Scope, e.DoneWhen, dateString(e.StartsOn), dateString(e.EndsOn)}
		}
	}
	return nil
}

func (s *Service) loadRelations(ctx context.Context, a *Actor, i db.Issue, d *Detail) error {
	links, err := s.q.IssueLinks(ctx, i.ID, a.ID(), a.reach(ScopeIssuesRead))
	if err != nil {
		return err
	}
	for _, l := range links {
		rel := l.Kind
		if rel == "blocks" && !l.Outgoing {
			rel = "blocked_by"
		}
		d.Links = append(d.Links, LinkView{l.ID, rel, refOf(l.Key, l.Number), l.Title, l.Status, l.Hue, l.Closed, l.Reason, l.Source})
	}
	back, err := s.q.Backlinks(ctx, i.ID, a.ID(), a.reach(ScopeIssuesRead))
	if err != nil {
		return err
	}
	seen := map[uuid.UUID]bool{}
	for _, b := range back {
		if !seen[b.ID] {
			seen[b.ID] = true
			d.Backlinks = append(d.Backlinks, LinkView{ID: b.ID, Relation: "mentioned", Key: refOf(b.Key, b.Number), Title: b.Title, Hue: b.Hue, Closed: b.Closed})
		}
	}
	if i.ParentID == nil {
		return nil
	}
	up, err := s.q.Ancestors(ctx, i.ID)
	for _, p := range up {
		d.Ancestors = append(d.Ancestors, LinkView{ID: p.ID, Relation: p.Type, Key: refOf(d.Project, p.Number), Title: p.Title})
	}
	return err
}

// codeReader tells who may see what a private repository contains.
func codeReader(a *Actor, x Access, private bool, audience []uuid.UUID) bool {
	if !private {
		return true
	}
	if a.User == nil || !x.Member {
		return false
	}
	if x.Role == domain.RoleOwner {
		return true
	}
	for _, id := range audience {
		if id == a.User.ID {
			return true
		}
	}
	return false
}

func (s *Service) loadCode(ctx context.Context, a *Actor, i db.Issue, d *Detail) error {
	commits, err := s.q.IssueCommits(ctx, i.ID)
	if err != nil {
		return err
	}
	at := map[string]int{}
	for _, c := range commits {
		if !codeReader(a, d.Access, c.Private, c.Audience) {
			continue
		}
		url := s.repoURL(c.Provider, c.Owner, c.Name) + "/commit/" + c.Sha
		if n, ok := at[c.Sha]; ok {
			d.Commits[n].Hosts = append(d.Commits[n].Hosts, c.Provider)
			continue
		}
		at[c.Sha] = len(d.Commits)
		d.Commits = append(d.Commits, CommitView{c.Sha, c.Title, c.Author, url, []string{c.Provider}, c.CommittedAt})
	}
	pulls, err := s.q.IssuePulls(ctx, i.ID)
	for _, p := range pulls {
		if codeReader(a, d.Access, p.Private, p.Audience) {
			d.Pulls = append(d.Pulls, PullView{p.Provider, p.Number, p.Title, p.Url, p.State, p.Checks, p.Author})
		}
	}
	return err
}

func (s *Service) loadMine(ctx context.Context, a *Actor, i db.Issue, d *Detail) error {
	if a.User == nil {
		return nil
	}
	var err error
	if d.Following, err = s.q.IsSubscribed(ctx, a.User.ID, i.ID); err != nil {
		return err
	}
	d.Favorite, err = s.q.IsFavorite(ctx, a.User.ID, "issue", i.ID)
	return err
}

func (s *Service) Children(ctx context.Context, a *Actor, ref string) ([]Card, error) {
	i, x, err := s.readable(ctx, a, ref, ReadIssues)
	if err != nil {
		return nil, err
	}
	p, err := s.cards(ctx, a, Filter{Projects: []string{x.Project.Key}, Parent: i.ID.String(), State: "all", Sort: "manual", Limit: 200, internal: true}, nil)
	return p.Items, err
}

func (s *Service) History(ctx context.Context, a *Actor, ref string) ([]db.RevisionsRow, error) {
	i, _, err := s.readable(ctx, a, ref, ReadIssues)
	if err != nil {
		return nil, err
	}
	r, err := s.q.Revisions(ctx, &i.ID)
	return r, translate(err)
}
