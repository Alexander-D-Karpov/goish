package web

import (
	"errors"
	"html/template"
	"net/url"
	"slices"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

type projectData struct {
	Description template.HTML
	Activity    []service.ActivityView
	Overdue     int64
	Done        int64
	Issues      service.Page
	State       string
	Members     []db.ListMembersRow
	Events      []service.GitEventView
	Transfer    bool
}

func (p *page) projectHome() error {
	x, err := p.project("overview", service.ReadProject)
	if err != nil {
		return err
	}
	key := x.Project.Key
	d := projectData{Description: p.html(x.Project.Description), State: p.query("state"), Transfer: x.Project.TransferTo != nil && p.actor.User != nil && *x.Project.TransferTo == p.actor.User.ID}
	if !x.Member {
		f := service.Filter{Projects: []string{key}, Sort: "activity", Cursor: p.query("cursor")}
		switch d.State {
		case "progress":
			f.Groups = []string{domain.GroupProgress, domain.GroupReview, domain.GroupTesting}
		case "fixed":
			f.State = "closed"
		}
		if d.Issues, err = p.web.svc.Issues(p.ctx(), p.actor, f); err != nil {
			return err
		}
		p.view.Bare = p.actor.User == nil
		return p.render("project-public", x.Project.Name, d)
	}
	if d.Activity, err = p.web.svc.ProjectActivity(p.ctx(), p.actor, key, 20); err != nil {
		return err
	}
	if d.Members, err = p.web.svc.Members(p.ctx(), p.actor, key); err != nil {
		return err
	}
	if d.Events, err = p.web.svc.GitFeed(p.ctx(), p.actor, key); err != nil {
		return err
	}
	d.Events = d.Events[:min(len(d.Events), 5)]
	if d.Overdue, d.Done, err = p.web.svc.ProjectNumbers(p.ctx(), x); err != nil {
		return err
	}
	return p.render("project", x.Project.Name, d)
}

func (p *page) projectBoard() error {
	x, err := p.project("board", service.ReadIssues)
	if err != nil {
		return err
	}
	d := boardData{Filter: p.filter(), AllDone: p.query("all_done") == "1"}
	if d.Board, _, err = p.web.svc.ProjectBoard(p.ctx(), p.actor, x.Project.Key, d.Filter, d.AllDone); err != nil {
		return err
	}
	d.Edit = x.Can(service.EditIssue)
	return p.render("project-board", x.Project.Name, d)
}

func (p *page) projectIssues() error {
	x, err := p.project("issues", service.ReadIssues)
	if err != nil {
		return err
	}
	key := x.Project.Key
	d := listData{Filter: p.filter(), Scope: "project"}
	d.Filter.Projects = []string{key}
	if d.Filter.Sort == "" {
		d.Filter.Sort = "priority"
	}
	if d.Page, err = p.web.svc.Issues(p.ctx(), p.actor, d.Filter); err != nil {
		return err
	}
	if d.Total, err = p.web.svc.CountIssues(p.ctx(), p.actor, d.Filter); err != nil {
		return err
	}
	if d.Labels, err = p.web.svc.Labels(p.ctx(), p.actor, key); err != nil {
		return err
	}
	if d.Columns, err = p.web.svc.Statuses(p.ctx(), p.actor, key); err != nil {
		return err
	}
	if x.Member {
		if d.Members, err = p.web.svc.Members(p.ctx(), p.actor, key); err != nil {
			return err
		}
	}
	if d.Views, err = p.web.svc.Views(p.ctx(), p.actor); err != nil {
		return err
	}
	d.Views = slices.DeleteFunc(d.Views, func(v service.SavedView) bool { return v.Project != key })
	return p.render("project-issues", x.Project.Name, d)
}

func (p *page) roadmap() error {
	x, err := p.project("roadmap", service.ReadIssues)
	if err != nil {
		return err
	}
	r, err := p.web.svc.Roadmap(p.ctx(), p.actor, x.Project.Key)
	if err != nil {
		return err
	}
	return p.render("roadmap", x.Project.Name, r)
}

func (p *page) releases() error {
	x, err := p.project("releases", service.ReadIssues)
	if err != nil {
		return err
	}
	l, err := p.web.svc.Releases(p.ctx(), p.actor, x.Project.Key)
	if err != nil {
		return err
	}
	return p.render("releases", x.Project.Name, l)
}

type releaseData struct {
	service.ReleaseView
	HTML  template.HTML
	Next  []service.ReleaseView
	Open  []service.Card
	Final []service.Card
}

func (p *page) release() error {
	x, err := p.project("releases", service.ReadIssues)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(p.PathValue("id"))
	if err != nil {
		return domain.ErrNotFound
	}
	v, rx, err := p.web.svc.Release(p.ctx(), p.actor, id)
	if err != nil {
		return err
	}
	if rx.Project.ID != x.Project.ID {
		return domain.ErrNotFound
	}
	d := releaseData{ReleaseView: v, HTML: p.html(v.Notes)}
	for _, c := range v.Cards {
		if c.ClosedAt == nil {
			d.Open = append(d.Open, c)
		} else {
			d.Final = append(d.Final, c)
		}
	}
	all, err := p.web.svc.Releases(p.ctx(), p.actor, x.Project.Key)
	if err != nil {
		return err
	}
	d.Next = slices.DeleteFunc(all, func(r service.ReleaseView) bool { return r.ID == id || r.State == "released" || r.State == "cancelled" })
	return p.render("release", v.Name, d)
}

func (p *page) members() error {
	x, err := p.project("members", service.ReadProject)
	if err != nil {
		return err
	}
	var d struct {
		People  []db.ListMembersRow
		Invites []db.ListInvitationsRow
		Bans    []db.ListBansRow
	}
	if d.People, err = p.web.svc.Members(p.ctx(), p.actor, x.Project.Key); err != nil {
		return err
	}
	if x.Can(service.ManageMembers) {
		if d.Invites, err = p.web.svc.Invitations(p.ctx(), p.actor, x.Project.Key); err != nil {
			return err
		}
		if d.Bans, err = p.web.svc.Bans(p.ctx(), p.actor, x.Project.Key); err != nil {
			return err
		}
	}
	return p.render("members", x.Project.Name, d)
}

type settingsData struct {
	Section   string
	Preview   service.VisibilityPreview
	Members   []db.ListMembersRow
	Policy    service.PolicyView
	Repos     []service.RepositoryView
	Statuses  []db.ProjectStatus
	Labels    []db.Label
	Forms     []service.ReportTemplate
	Mail      service.MailRoute
	Rules     service.PullRules
	Events    []service.GitEventView
	HasMail   bool
	Gitea     string
	Connected bool
}

func (p *page) projectSettings() error {
	section := p.PathValue("section")
	perm := service.Configure
	if domain.In([]string{"codex", "repositories", "mail"}, section) {
		perm = service.Administer
	}
	x, err := p.project("settings", perm)
	if errors.Is(err, domain.ErrArchived) {
		x, err = p.project("settings", service.ReadProject)
		if err == nil && x.Role < domain.RoleMaintainer {
			err = domain.ErrForbidden
		}
	}
	if err != nil {
		return err
	}
	s, key := p.web.svc, x.Project.Key
	d := settingsData{Section: section, HasMail: p.web.opt.HasMail, Gitea: p.web.opt.GiteaURL, Rules: service.PullRules{Opened: x.Project.PullOpenedStatus, Merged: x.Project.PullMergedStatus}}
	switch section {
	case "":
		d.Section = "general"
		if x.Role == domain.RoleOwner && x.Project.ArchivedAt == nil {
			if d.Preview, err = s.VisibilityPreview(p.ctx(), p.actor, key); err == nil {
				d.Members, err = s.Members(p.ctx(), p.actor, key)
			}
		}
	case "codex":
		if d.Policy, err = s.Policy(p.ctx(), p.actor, key); err == nil {
			var c service.CodexSettings
			c, err = s.CodexSettings(p.ctx())
			d.Connected = c.Connected && !c.Paused
		}
	case "columns":
		d.Statuses, err = s.Statuses(p.ctx(), p.actor, key)
	case "labels":
		if d.Labels, err = s.Labels(p.ctx(), p.actor, key); err == nil {
			d.Forms, err = s.ReportTemplates(p.ctx(), p.actor, key)
		}
	case "repositories":
		if d.Repos, err = s.Repositories(p.ctx(), p.actor, key); err == nil {
			if d.Statuses, err = s.Statuses(p.ctx(), p.actor, key); err == nil {
				if d.Members, err = s.Members(p.ctx(), p.actor, key); err == nil {
					d.Events, err = s.GitFeed(p.ctx(), p.actor, key)
				}
			}
		}
	case "mail":
		d.Mail, err = s.MailRoute(p.ctx(), p.actor, key)
	default:
		err = domain.ErrNotFound
	}
	if err != nil {
		return err
	}
	return p.render("project-settings", x.Project.Name, d)
}

func (p *page) report() error {
	x, err := p.project("report", service.ReadProject)
	if err != nil {
		return err
	}
	if p.actor.User == nil {
		if !x.Project.PublicReports {
			return domain.ErrForbidden
		}
		return p.redirect("/login?next=" + url.QueryEscape(p.URL.RequestURI()))
	}
	if !x.Can(service.Report) {
		return domain.ErrForbidden.WithMessage("This project does not accept reports from you")
	}
	forms, err := p.web.svc.ReportTemplates(p.ctx(), p.actor, x.Project.Key)
	if err != nil {
		return err
	}
	p.view.Bare = true
	return p.render("report", p.t("Report a bug"), struct {
		Forms []service.ReportTemplate
		Text  string
	}{forms, p.query("text")})
}

func (p *page) reportSent() error {
	x, err := p.project("report", service.ReadProject)
	if err != nil {
		return err
	}
	p.view.Bare = true
	var c *service.Card
	if ref := p.query("key"); ref != "" {
		v, err := p.web.svc.Card(p.ctx(), p.actor, ref)
		if err != nil {
			return err
		}
		c = &v
	}
	return p.render("report-sent", x.Project.Name, c)
}
