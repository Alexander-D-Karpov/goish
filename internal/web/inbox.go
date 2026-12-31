package web

import (
	"slices"
	"strings"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/service"
)

type inboxData struct {
	service.TriageQueue
	Slice string
	Key   string
	Open  *issueData
}

func (p *page) inbox() error {
	d := inboxData{Slice: p.query("slice"), Key: strings.ToUpper(p.query("project"))}
	f := service.Filter{}
	switch d.Slice {
	case "ready":
		f.Analysis = []string{"ready", "needs_review"}
	case "permission":
		f.Analysis = []string{"needs_approval"}
	case "analyzing":
		f.Analysis = []string{"queued", "running", "retry_wait", "paused"}
	case "failed":
		f.Analysis = []string{"failed"}
	case "waiting":
		f.State = "all"
	}
	var err error
	if d.TriageQueue, err = p.web.svc.Triage(p.ctx(), p.actor, d.Key, f); err != nil {
		return err
	}
	if d.Slice == "waiting" {
		d.Items = slices.DeleteFunc(d.Items, func(c service.Card) bool { return !c.NeedsReply })
	}
	ref := p.PathValue("ref")
	if ref == "" && len(d.Items) > 0 {
		ref = d.Items[0].Key()
	} else if ref != "" {
		p.view.Path = "/inbox/one"
	}
	if ref != "" {
		p.SetPathValue("ref", ref)
		one, err := p.loadIssue()
		if err != nil {
			return err
		}
		d.Open = &one
	}
	return p.render("inbox", p.t("Inbox"), d)
}

func (p *page) notifications() error {
	rows, unread, err := p.web.svc.Notifications(p.ctx(), p.actor, 0)
	if err != nil {
		return err
	}
	invites, err := p.web.svc.MyInvitations(p.ctx(), p.actor)
	if err != nil {
		return err
	}
	drafts, err := p.web.svc.Drafts(p.ctx(), p.actor)
	if err != nil {
		return err
	}
	return p.render("notifications", p.t("Notifications"), struct {
		Rows    []service.Notice
		Unread  int64
		Invites []service.InvitationView
		Drafts  []db.OwnDraftsRow
	}{rows, unread, invites, drafts})
}

func (p *page) held() error {
	q, err := p.web.svc.Triage(p.ctx(), p.actor, "", service.Filter{Limit: 1})
	if err != nil {
		return err
	}
	return p.render("held", p.t("Held reports"), q)
}
