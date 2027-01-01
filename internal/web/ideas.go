package web

import (
	"html/template"
	"slices"
	"strconv"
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
	PlanThread string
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
	if v.Result != "" && p.view.User.Chat {
		if thread, e := p.web.svc.Queries().LastIdeaThread(p.ctx(), &id, p.actor.User.ID); e == nil {
			d.PlanThread = thread.String()
		}
	}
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

func (p *page) planIdea() error {
	if err := p.web.auth.CheckForm(p.Request, p.PostFormValue("_csrf")); err != nil {
		return err
	}
	if !p.view.User.Chat {
		return domain.ErrForbidden
	}
	var id uuid.UUID
	var version int64
	if p.PathValue("id") == "" {
		title := p.PostFormValue("title")
		i, err := p.web.svc.CreateIdea(p.ctx(), p.actor, service.IdeaInput{Title: &title})
		if err != nil {
			return err
		}
		id, version = i.ID, i.Version
	} else {
		var err error
		id, err = uuid.Parse(p.PathValue("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		version, err = strconv.ParseInt(p.PostFormValue("version"), 10, 64)
		if err != nil || version < 1 {
			return domain.ErrPrecondition
		}
	}
	thread, err := p.web.svc.PlanIdea(p.ctx(), p.actor, id, version)
	if err != nil {
		return err
	}
	return p.redirect("/codex/" + thread.String())
}

func (p *page) commitPlan() error {
	if err := p.web.auth.CheckForm(p.Request, p.PostFormValue("_csrf")); err != nil {
		return err
	}
	thread, err := uuid.Parse(p.PathValue("thread"))
	if err != nil {
		return domain.ErrNotFound
	}
	msg, err := uuid.Parse(p.PostFormValue("message"))
	if err != nil {
		return domain.ErrInvalid
	}
	if err = p.web.svc.ApplyIdeaPlan(p.ctx(), p.actor, thread, msg, p.PostFormValue("public") == "1"); err != nil {
		return err
	}
	return p.redirect("/codex/" + thread.String())
}
