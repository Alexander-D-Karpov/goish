package service

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type IdeaView struct {
	ID         uuid.UUID   `json:"id"`
	Title      string      `json:"title"`
	Body       string      `json:"body"`
	Links      []string    `json:"links"`
	Tags       []string    `json:"tags"`
	State      string      `json:"state"`
	Project    string      `json:"project,omitempty"`
	Hue        string      `json:"-"`
	Collection string      `json:"collection,omitempty"`
	Value      *int32      `json:"value,omitempty"`
	Effort     *int32      `json:"effort,omitempty"`
	Pinned     bool        `json:"pinned"`
	RemindOn   string      `json:"remind_on,omitempty"`
	Result     string      `json:"result,omitempty"`
	Merged     []uuid.UUID `json:"merged,omitempty"`
	Files      []FileView  `json:"files,omitempty"`
	Version    int64       `json:"version"`
	Deleted    bool        `json:"deleted,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`
}

// ideaView hides a linked project once the owner or the token cannot open it.
func (s *Service) ideaView(ctx context.Context, a *Actor, i db.Idea) IdeaView {
	v := IdeaView{ID: i.ID, Title: i.Title, Body: i.Body, Links: i.Links, Tags: i.Tags, State: i.State, Collection: i.Collection, Value: i.Value, Effort: i.Effort, Pinned: i.Pinned,
		RemindOn: dateString(i.RemindOn), Version: i.Version, Deleted: i.DeletedAt != nil, CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt}
	if i.ProjectID != nil {
		if p, err := s.q.GetProject(ctx, *i.ProjectID); err == nil {
			if _, err := s.projectAccess(ctx, a, p); err == nil {
				v.Project, v.Hue = p.Key, p.Hue
			}
		}
	}
	return v
}

type IdeaInput struct {
	Version    int64              `json:"version,omitempty"`
	Title      *string            `json:"title,omitempty"`
	Body       *string            `json:"body,omitempty"`
	Links      *[]string          `json:"links,omitempty"`
	Tags       *[]string          `json:"tags,omitempty"`
	State      *string            `json:"state,omitempty"`
	Project    domain.Opt[string] `json:"project,omitzero"`
	RemindOn   domain.Opt[string] `json:"remind_on,omitzero"`
	Collection *string            `json:"collection,omitempty"`
	Value      domain.Opt[int32]  `json:"value,omitzero"`
	Effort     domain.Opt[int32]  `json:"effort,omitzero"`
	Pinned     *bool              `json:"pinned,omitempty"`
	Files      []uuid.UUID        `json:"files,omitempty"`
}

func (tx *Tx) applyIdea(ctx context.Context, i *db.Idea, in IdeaInput) (err error) {
	if in.Title != nil {
		if i.Title, err = domain.Title("title", *in.Title); err != nil {
			return err
		}
	}
	if in.Body != nil {
		if i.Body, err = domain.Text("body", *in.Body, bodyLimit); err != nil {
			return err
		}
	}
	if in.State != nil {
		if !domain.In(domain.IdeaStates, *in.State) {
			return domain.Invalid("state", "Choose a state from the list")
		}
		i.State = *in.State
	}
	if in.Tags != nil {
		i.Tags = cleanList(*in.Tags, 20, 40)
	}
	if in.Links != nil {
		i.Links = []string{}
		for _, l := range cleanList(*in.Links, 20, 2000) {
			u, err := url.Parse(l)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return domain.Invalid("links", "Links start with https://")
			}
			i.Links = append(i.Links, l)
		}
	}
	if in.Project.Set {
		i.ProjectID = nil
		if key := deref(in.Project.Value); key != "" {
			x, err := tx.s.Project(ctx, tx.actor, strings.ToUpper(key))
			if err != nil {
				return domain.Invalid("project", "Choose a project you can open")
			}
			i.ProjectID = &x.Project.ID
		}
	}
	if in.RemindOn.Set {
		if i.RemindOn, err = domain.ParseDate("remind_on", deref(in.RemindOn.Value)); err != nil {
			return err
		}
	}
	if in.Collection != nil {
		i.Collection = domain.Shorten(*in.Collection, 60)
	}
	for _, score := range []struct {
		in  domain.Opt[int32]
		out **int32
	}{{in.Value, &i.Value}, {in.Effort, &i.Effort}} {
		if score.in.Set {
			if v := score.in.Value; v != nil && (*v < 1 || *v > 5) {
				return domain.Invalid("value", "Choose from 1 to 5")
			}
			*score.out = score.in.Value
		}
	}
	set(&i.Pinned, in.Pinned)
	return nil
}

func cleanList(in []string, count, size int) []string {
	out := []string{}
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" && len(v) <= size && len(out) < count && !domain.In(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func (s *Service) CreateIdea(ctx context.Context, a *Actor, in IdeaInput) (IdeaView, error) {
	return run(ctx, s, a, "create_idea", in, func(tx *Tx) (IdeaView, error) {
		if err := a.personal(ScopeIdeasWrite); err != nil {
			return IdeaView{}, err
		}
		i := db.Idea{State: "new", Tags: []string{}, Links: []string{}}
		if in.Title == nil {
			in.Title = new(string)
		}
		if err := tx.applyIdea(ctx, &i, in); err != nil {
			return IdeaView{}, err
		}
		i, err := tx.Queries.CreateIdea(ctx, db.CreateIdeaParams{OwnerID: a.User.ID, ProjectID: i.ProjectID, Title: i.Title, Body: i.Body, Links: i.Links, Tags: i.Tags, State: i.State, RemindOn: i.RemindOn})
		if err != nil {
			return IdeaView{}, err
		}
		if err := tx.attach(ctx, in.Files, nil, nil, &i.ID); err != nil {
			return IdeaView{}, err
		}
		return s.ideaView(ctx, a, i), tx.ideaEvent(ctx, i)
	})
}

func (tx *Tx) ideaEvent(ctx context.Context, i db.Idea) error {
	_, err := tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "idea", UserID: &i.OwnerID, IdeaID: &i.ID, ActorID: tx.actor.ID(), Version: i.Version, Data: raw(map[string]any{})})
	return err
}

func (tx *Tx) saveIdea(ctx context.Context, i db.Idea) (db.Idea, error) {
	saved, err := tx.SaveIdea(ctx, db.SaveIdeaParams{ID: i.ID, Version: i.Version, ProjectID: i.ProjectID, Title: i.Title, Body: i.Body, Links: i.Links, Tags: i.Tags, State: i.State, Pinned: i.Pinned, RemindOn: i.RemindOn,
		Collection: i.Collection, Value: i.Value, Effort: i.Effort, MergedInto: i.MergedInto, DeletedAt: i.DeletedAt})
	if err != nil {
		return saved, err
	}
	return saved, tx.ideaEvent(ctx, saved)
}

func (tx *Tx) lockIdea(ctx context.Context, id uuid.UUID, version int64) (db.Idea, error) {
	if err := tx.actor.personal(ScopeIdeasWrite); err != nil {
		return db.Idea{}, err
	}
	i, err := tx.LockIdea(ctx, id, tx.actor.User.ID)
	if err != nil {
		return i, err
	}
	if version >= 0 && i.Version != version {
		return i, stale(version, i.Version)
	}
	return i, nil
}

func (s *Service) UpdateIdea(ctx context.Context, a *Actor, id uuid.UUID, in IdeaInput) (IdeaView, error) {
	return run(ctx, s, a, "update_idea", in, func(tx *Tx) (IdeaView, error) {
		i, err := tx.lockIdea(ctx, id, in.Version)
		if err != nil {
			return IdeaView{}, err
		}
		if err := tx.applyIdea(ctx, &i, in); err != nil {
			return IdeaView{}, err
		}
		if err := tx.attach(ctx, in.Files, nil, nil, &i.ID); err != nil {
			return IdeaView{}, err
		}
		i, err = tx.saveIdea(ctx, i)
		return s.ideaView(ctx, a, i), err
	})
}

func (s *Service) DeleteIdea(ctx context.Context, a *Actor, id uuid.UUID, deleted bool) (IdeaView, error) {
	return run(ctx, s, a, "delete_idea", []any{id, deleted}, func(tx *Tx) (IdeaView, error) {
		i, err := tx.lockIdea(ctx, id, -1)
		if err != nil {
			return IdeaView{}, err
		}
		i.DeletedAt = nil
		if deleted {
			i.DeletedAt = ptr(s.now())
		}
		i, err = tx.saveIdea(ctx, i)
		return s.ideaView(ctx, a, i), err
	})
}

// MergeIdeas keeps every source and points it at the target.
func (s *Service) MergeIdeas(ctx context.Context, a *Actor, target uuid.UUID, sources []uuid.UUID) (IdeaView, error) {
	return run(ctx, s, a, "merge_ideas", []any{target, sources}, func(tx *Tx) (IdeaView, error) {
		t, err := tx.lockIdea(ctx, target, -1)
		if err != nil {
			return IdeaView{}, err
		}
		if t.MergedInto != nil || len(sources) == 0 || len(sources) > 20 {
			return IdeaView{}, domain.Invalid("sources", "Choose from 1 to 20 ideas")
		}
		for _, id := range sources {
			i, err := tx.lockIdea(ctx, id, -1)
			if err != nil {
				return IdeaView{}, err
			}
			if i.ID == t.ID || i.MergedInto != nil || i.DeletedAt != nil {
				return IdeaView{}, domain.Invalid("sources", "Choose ideas that are not merged yet")
			}
			t.Body = strings.TrimSpace(t.Body + "\n\n## " + i.Title + "\n\n" + i.Body)
			t.Tags = cleanList(append(t.Tags, i.Tags...), 20, 40)
			i.MergedInto, i.State = &t.ID, "archived"
			if _, err := tx.saveIdea(ctx, i); err != nil {
				return IdeaView{}, err
			}
		}
		if t.Body, err = domain.Text("body", t.Body, bodyLimit); err != nil {
			return IdeaView{}, err
		}
		t, err = tx.saveIdea(ctx, t)
		return s.ideaView(ctx, a, t), err
	})
}

func (s *Service) Idea(ctx context.Context, a *Actor, id uuid.UUID) (IdeaView, error) {
	if err := a.personal(ScopeIdeasRead); err != nil {
		return IdeaView{}, err
	}
	i, err := s.q.GetIdea(ctx, id, a.User.ID)
	if err != nil {
		return IdeaView{}, translate(err)
	}
	v := s.ideaView(ctx, a, i)
	files, err := s.q.IdeaFiles(ctx, &id)
	if err != nil {
		return v, translate(err)
	}
	for _, f := range files {
		v.Files = append(v.Files, fileView(f))
	}
	merged, err := s.q.MergedIdeas(ctx, &id)
	if err != nil {
		return v, translate(err)
	}
	for _, m := range merged {
		v.Merged = append(v.Merged, m.ID)
	}
	if c, err := s.q.GetConversion(ctx, id); err == nil {
		if p, err := s.q.GetProject(ctx, c.ResultProject); err == nil {
			if _, err := s.projectAccess(ctx, a, p); err == nil {
				v.Result = c.ResultKey
			}
		}
	}
	return v, nil
}

type IdeaFilter struct {
	Search     string
	State      string
	Tag        string
	Project    string
	Collection string
	Sort       string
	Deleted    bool
	Limit      int
}

func (s *Service) Ideas(ctx context.Context, a *Actor, f IdeaFilter) ([]IdeaView, error) {
	if err := a.personal(ScopeIdeasRead); err != nil {
		return nil, err
	}
	order := map[string]string{"value": "i.value desc nulls last, i.effort nulls last,", "effort": "i.effort nulls last, i.value desc nulls last,"}[f.Sort]
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 200
	}
	rows, err := many[db.Idea](ctx, s.pool, `select i.* from ideas i left join projects p on p.id = i.project_id where i.owner_id = $1 and (i.deleted_at is not null) = $2
		and ($3 = '' or i.state = $3) and ($3 <> '' or $2 or i.state <> 'archived') and ($4 = '' or $4 = any (i.tags)) and ($5 = '' or ($5 = 'none' and i.project_id is null) or p.key = $5)
		and ($6 = '' or i.collection = $6) and ($7 = '' or i.search @@ websearch_to_tsquery('russian', $7) or i.search @@ websearch_to_tsquery('english', $7) or i.title ilike '%' || $7 || '%')
		order by (i.state='done'), i.pinned desc, `+order+` i.created_at desc limit $8`, a.User.ID, f.Deleted, f.State, f.Tag, f.Project, f.Collection, f.Search, f.Limit)
	if err != nil {
		return nil, err
	}
	out := make([]IdeaView, 0, len(rows))
	for _, i := range rows {
		out = append(out, s.ideaView(ctx, a, i))
	}
	return out, nil
}

type ConvertIdea struct {
	Version int64          `json:"version"`
	Kind    string         `json:"kind" jsonschema:"issue, project or tree"`
	Project string         `json:"project,omitempty"`
	Issue   *CreateIssue   `json:"issue,omitempty"`
	Create  *CreateProject `json:"new_project,omitempty"`
	Tree    []TreeNode     `json:"tree,omitempty"`
	Body    bool           `json:"copy_description,omitempty"`
	Files   []uuid.UUID    `json:"copy_files,omitempty"`
	Public  bool           `json:"confirm_public,omitempty"`
}

type ConversionPreview struct {
	Kind      string         `json:"kind"`
	Audience  string         `json:"audience" jsonschema:"who will be able to read the result"`
	Public    bool           `json:"public"`
	Issue     *CreateIssue   `json:"issue,omitempty"`
	Project   *CreateProject `json:"project,omitempty"`
	Tree      []TreeNode     `json:"tree,omitempty"`
	FileNames []string       `json:"files,omitempty"`
}

type Conversion struct {
	Kind      string    `json:"kind"`
	Key       string    `json:"key"`
	URL       string    `json:"url"`
	ProjectID uuid.UUID `json:"project_id"`
}

// resolveConversion computes exactly what other people would receive.
func (tx *Tx) resolveConversion(ctx context.Context, i db.Idea, in *ConvertIdea) (ConversionPreview, *Access, []db.File, error) {
	out := ConversionPreview{Kind: in.Kind}
	var files []db.File
	all, err := tx.IdeaFiles(ctx, &i.ID)
	if err != nil {
		return out, nil, nil, err
	}
	for _, id := range in.Files {
		for _, f := range all {
			if f.ID == id {
				files, out.FileNames = append(files, f), append(out.FileNames, f.Name)
			}
		}
	}
	if len(files) != len(in.Files) {
		return out, nil, nil, domain.Invalid("copy_files", "Choose files of this idea")
	}
	if in.Kind == "project" {
		if err := tx.actor.personal(ScopeProjectsCreate); err != nil {
			return out, nil, nil, err
		}
		if in.Create == nil {
			in.Create = &CreateProject{}
		}
		if in.Create.Name == "" {
			in.Create.Name = domain.Shorten(i.Title, 100)
		}
		if in.Body && in.Create.Description == "" {
			in.Create.Description = domain.Shorten(i.Body, 10000)
		}
		in.Create.Visibility = "private"
		if err := in.Create.validate(tx.actor.User); err != nil {
			return out, nil, nil, err
		}
		out.Project, out.Audience = in.Create, "only you"
		return out, nil, files, nil
	}
	p, err := tx.GetProjectByKey(ctx, strings.ToUpper(in.Project))
	if err != nil {
		return out, nil, nil, domain.Invalid("project", "Choose a project you can open")
	}
	x, err := tx.require(ctx, p.ID, EditIssue)
	if err != nil {
		return out, nil, nil, err
	}
	out.Audience, out.Public = "members of "+p.Name, p.Visibility == "public"
	if out.Public {
		out.Audience = "everyone"
	}
	if in.Kind == "tree" {
		if len(in.Tree) < 1 || len(in.Tree) > 50 {
			return out, nil, nil, domain.Invalid("tree", "A plan has from 1 to 50 items")
		}
		out.Tree = in.Tree
		return out, &x, files, nil
	}
	if in.Kind != "issue" {
		return out, nil, nil, domain.Invalid("kind", "Choose issue, project or tree")
	}
	if in.Issue == nil {
		in.Issue = &CreateIssue{}
	}
	if in.Issue.Title == "" {
		in.Issue.Title = i.Title
	}
	if in.Body && in.Issue.Body == "" {
		in.Issue.Body = i.Body
	}
	in.Issue.Files = nil
	out.Issue = in.Issue
	return out, &x, files, nil
}

func (s *Service) PreviewConversion(ctx context.Context, a *Actor, id uuid.UUID, in ConvertIdea) (ConversionPreview, error) {
	var out ConversionPreview
	if err := a.personal(ScopeIdeasRead); err != nil {
		return out, err
	}
	err := s.tx(ctx, a, func(tx *Tx) error {
		i, err := tx.GetIdea(ctx, id, a.User.ID)
		if err != nil {
			return err
		}
		out, _, _, err = tx.resolveConversion(ctx, i, &in)
		return err
	})
	return out, err
}

func (s *Service) ConvertIdea(ctx context.Context, a *Actor, id uuid.UUID, in ConvertIdea) (Conversion, error) {
	return run(ctx, s, a, "convert_idea", in, func(tx *Tx) (Conversion, error) { return tx.convertIdea(ctx, id, in) })
}

func (tx *Tx) convertIdea(ctx context.Context, id uuid.UUID, in ConvertIdea) (Conversion, error) {
	a := tx.actor
	if err := a.personal(ScopeIdeasConvert); err != nil {
		return Conversion{}, err
	}
	i, err := tx.LockIdea(ctx, id, a.User.ID)
	if err != nil {
		return Conversion{}, err
	}
	if c, err := tx.GetConversion(ctx, id); err == nil {
		return Conversion{Kind: c.Kind, Key: c.ResultKey, URL: tx.s.resultURL(c.Kind, c.ResultKey), ProjectID: c.ResultProject}, nil
	}
	if i.Version != in.Version {
		return Conversion{}, stale(in.Version, i.Version)
	}
	if i.DeletedAt != nil {
		return Conversion{}, domain.ErrNotFound
	}
	preview, x, files, err := tx.resolveConversion(ctx, i, &in)
	if err != nil {
		return Conversion{}, err
	}
	if preview.Public && !in.Public {
		return Conversion{}, domain.ErrConfirm.WithMessage("Everyone will be able to read this. Confirm that you want to publish it").With(map[string]any{"reason": "public"})
	}
	out := Conversion{Kind: in.Kind}
	var toIssue, toProject *uuid.UUID
	var issue db.Issue
	switch in.Kind {
	case "project":
		p, err := tx.createProject(ctx, *in.Create)
		if err != nil {
			return out, err
		}
		out.Key, out.ProjectID, toProject = p.Key, p.ID, &p.ID
	case "tree":
		refs, err := tx.applyTree(ctx, *x, in.Tree)
		if err != nil {
			return out, err
		}
		out.Key, out.ProjectID, toIssue = refs[0].Key, x.Project.ID, &refs[0].ID
	default:
		if issue, err = tx.createIssue(ctx, *x, *in.Issue); err != nil {
			return out, err
		}
		if in.Issue.Title == i.Title && isWork(issue.Type) {
			if _, err := tx.Unlock(ctx, issue.ID, "title"); err != nil {
				return out, err
			}
		}
		out.Key, out.ProjectID, toIssue = tx.s.issueRef(x.Project, issue).Key, x.Project.ID, &issue.ID
	}
	for _, f := range files {
		if issue.ID == uuid.Nil {
			break
		}
		c, err := tx.AddFile(ctx, db.AddFileParams{ID: uuid.New(), OwnerID: a.User.ID, Name: f.Name, Mime: f.Mime, Size: f.Size, Sha256: f.Sha256, StorageKey: f.StorageKey, PreviewKey: f.PreviewKey})
		if err != nil {
			return out, err
		}
		if err := tx.AttachFile(ctx, c.ID, &issue.ID, nil, nil); err != nil {
			return out, err
		}
	}
	if err := tx.AddConversion(ctx, i.ID, in.Kind, toIssue, toProject); err != nil {
		return out, err
	}
	i.State = "done"
	if _, err := tx.saveIdea(ctx, i); err != nil {
		return out, err
	}
	out.URL = tx.s.resultURL(in.Kind, out.Key)
	return out, nil
}

func (s *Service) resultURL(kind, key string) string {
	if kind == "project" {
		return s.opt.BaseURL + "/p/" + key
	}
	return s.opt.BaseURL + "/i/" + key
}
