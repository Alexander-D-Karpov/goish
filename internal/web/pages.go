package web

import (
	"strings"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/service"
)

type boardData struct {
	service.Board
	Mode     string
	Personal bool
	Filter   service.Filter
	AllDone  bool
	Projects []service.ProjectView
	Chosen   []string
	Edit     bool
	Statuses []db.ProjectStatus
}

// SelectedColumn keeps the mobile tab and its visible cards in sync after a live refresh.
func (d boardData) SelectedColumn(here string) string {
	selected := param(here, "col")
	target := "in_progress"
	if d.Mode == "plan" {
		target = "todo"
	}
	fallback := ""
	for _, c := range d.Columns {
		id := columnID(c)
		if selected == id {
			return id
		}
		if fallback == "" || c.Group == target {
			fallback = id
		}
	}
	return fallback
}

func (p *page) filter() service.Filter { return service.FilterFrom(p.URL.Query()) }

func (p *page) home() error {
	if p.actor.User == nil {
		return p.catalog()
	}
	return p.plan("plan")
}

func (p *page) plan(mode string) error {
	d := boardData{Mode: mode, Personal: true, Filter: p.filter(), AllDone: p.query("all_done") == "1", Edit: true}
	var err error
	if d.Board, err = p.web.svc.PersonalBoard(p.ctx(), p.actor, mode, d.Filter, d.AllDone); err != nil {
		return err
	}
	if mode == "projects" {
		if d.Projects, err = p.web.svc.Projects(p.ctx(), p.actor, "mine", ""); err != nil {
			return err
		}
		if d.Chosen, err = p.web.svc.BoardKeys(p.ctx(), p.actor); err != nil {
			return err
		}
	}
	return p.render("plan", p.t("My plan"), d)
}

type listData struct {
	service.Page
	Filter  service.Filter
	Total   int64
	Labels  []db.Label
	Members []db.ListMembersRow
	Columns []db.ProjectStatus
	Views   []service.SavedView
	Scope   string
}

func (p *page) assigned() error {
	f := p.filter()
	f.Assignees = []string{"me"}
	if f.Slice == "reply" || f.Slice == "unassigned" {
		f.Assignees = nil
	}
	if f.Sort == "" {
		f.Sort = "due"
	}
	return p.list("assigned", p.t("My plan"), f)
}

func (p *page) issues() error { return p.list("issues", p.t("Issues"), p.filter()) }

func (p *page) list(name, title string, f service.Filter) error {
	d := listData{Filter: f, Scope: name}
	var err error
	if d.Page, err = p.web.svc.Issues(p.ctx(), p.actor, f); err != nil {
		return err
	}
	if p.actor.User != nil {
		if d.Views, err = p.web.svc.Views(p.ctx(), p.actor); err != nil {
			return err
		}
	}
	return p.render(name, title, d)
}

func (p *page) catalog() error {
	list, err := p.web.svc.Projects(p.ctx(), p.actor, "public", p.query("q"))
	if err != nil {
		return err
	}
	p.view.Bare = true
	p.view.Meta = Meta{Title: "goish", Description: p.t("Report a bug or follow what is being fixed"), URL: p.view.base + "/", Image: p.view.base + "/og/goish.png", Index: true}
	var total int64
	for _, v := range list {
		total += v.Open
	}
	return p.render("catalog", p.t("Public projects"), struct {
		Projects []service.ProjectView
		Total    int64
	}{list, total})
}

func (p *page) projects() error {
	scope := p.query("scope")
	if scope == "" {
		scope = "mine"
	}
	list, err := p.web.svc.Projects(p.ctx(), p.actor, scope, p.query("q"))
	if err != nil {
		return err
	}
	return p.render("projects", p.t("Projects"), struct {
		List  []service.ProjectView
		Scope string
	}{list, scope})
}

func (p *page) newProject() error {
	return p.render("project-new", p.t("New project"), struct{ Gitea string }{p.web.opt.GiteaURL})
}

type moved string

func (m moved) Error() string { return "moved" }

func (p *page) favorites() error {
	cards, projects, err := p.web.svc.Favorites(p.ctx(), p.actor)
	if err != nil {
		return err
	}
	return p.render("favorites", p.t("Favorites"), struct {
		Cards    []service.Card
		Projects []service.ProjectView
	}{cards, projects})
}

func (p *page) search() error {
	q := strings.TrimSpace(p.query("q"))
	r, err := p.web.svc.Search(p.ctx(), p.actor, q, p.query("project"), p.query("archived") == "1")
	if err != nil {
		return err
	}
	if p.query("go") == "1" && len(r.Exact) == 1 && p.partial() == nil {
		return p.redirect("/i/" + r.Exact[0].Key)
	}
	p.view.Bare = p.actor.User == nil
	return p.render("search", p.t("Search"), struct {
		Query  string
		In     string
		Result service.SearchResult
	}{q, p.query("project"), r})
}
