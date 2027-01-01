package web

import (
	"html/template"
	"slices"
	"strings"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

func (p *page) ideas() error {
	f := service.IdeaFilter{Search: p.query("q"), State: p.query("state"), Tag: p.query("tag"), Project: p.query("project"), Collection: p.query("collection"), Sort: p.query("sort"), Deleted: p.query("deleted") == "1"}
	if f.State == "all" {
		f.State = ""
	} else if f.State == "" && !f.Deleted && f.Search == "" && f.Tag == "" && f.Project == "" && f.Collection == "" {
		f.State = "new"
	}
	list, err := p.web.svc.Ideas(p.ctx(), p.actor, f)
	if err != nil {
		return err
	}
	return p.render("ideas", p.t("Ideas"), struct {
		List   []service.IdeaView
		Filter service.IdeaFilter
	}{list, f})
}

type ideaData struct {
	service.IdeaView
	HTML     template.HTML
	Projects []service.ProjectView
	Mergers  []service.IdeaView
	Kind     string
	Target   *service.ProjectView
}

func (p *page) idea() error {
	id, err := uuid.Parse(p.PathValue("id"))
	if err != nil {
		return domain.ErrNotFound
	}
	v, err := p.web.svc.Idea(p.ctx(), p.actor, id)
	if err != nil {
		return err
	}
	d := ideaData{IdeaView: v, HTML: p.html(v.Body), Kind: p.query("kind")}
	if d.Projects, err = p.web.svc.Projects(p.ctx(), p.actor, "mine", ""); err != nil {
		return err
	}
	if strings.HasSuffix(p.URL.Path, "/convert") {
		if d.Kind == "" {
			d.Kind = "issue"
		}
		want := p.query("project")
		if want == "" {
			want = v.Project
		}
		d.Projects = slices.DeleteFunc(d.Projects, func(v service.ProjectView) bool { return domain.ParseRole(v.Role) < domain.RoleMember })
		for i := range d.Projects {
			if d.Projects[i].Key == want || (want == "" && i == 0) {
				d.Target = &d.Projects[i]
			}
		}
		return p.render("idea-convert", p.t("Turn this idea into"), d)
	}
	if d.Mergers, err = p.web.svc.Ideas(p.ctx(), p.actor, service.IdeaFilter{}); err != nil {
		return err
	}
	d.Mergers = slices.DeleteFunc(d.Mergers, func(m service.IdeaView) bool { return m.ID == id || m.State == "done" })
	return p.render("idea", v.Title, d)
}
