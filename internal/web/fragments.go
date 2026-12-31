package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/i18n"
	"go.akarpov.ru/goish/internal/service"
)

// cardPart returns one card and its place, so a live event never redraws a whole board.
func (p *page) cardPart() error {
	place, err := p.web.svc.Place(p.ctx(), p.actor, p.PathValue("id"), p.query("view"), p.query("mode"), p.filter(), p.query("all_done") == "1")
	if err != nil {
		return err
	}
	out := map[string]any{"gone": place.Card == nil, "column": place.Column, "order": place.Order, "total": place.Total, "work": ""}
	if place.Minutes > 0 {
		out["work"] = i18n.Hours(p.view.Lang, place.Minutes)
	}
	if place.Card != nil {
		var b strings.Builder
		if err := p.web.pages[p.view.Lang].ExecuteTemplate(&b, "card", map[string]any{"C": *place.Card, "View": p.query("view"), "Edit": place.Edit}); err != nil {
			return err
		}
		out["html"] = b.String()
	}
	p.w.Header().Set("Content-Type", "application/json")
	p.w.Header().Set("Cache-Control", "private, no-store")
	return json.NewEncoder(p.w).Encode(out)
}

// columnPart is the next page of one board column.
func (p *page) columnPart() error {
	var c service.Column
	var err error
	d := map[string]any{"View": "me", "Edit": true}
	if key := p.query("board"); key != "" {
		id, perr := uuid.Parse(p.PathValue("id"))
		if perr != nil {
			return domain.ErrNotFound
		}
		var x service.Access
		c, x, err = p.web.svc.ProjectColumn(p.ctx(), p.actor, key, id, p.filter(), p.query("all_done") == "1")
		d["View"], d["Edit"] = "project", x.Can(service.EditIssue)
	} else {
		c, err = p.web.svc.PersonalColumn(p.ctx(), p.actor, p.query("mode"), p.PathValue("id"), p.filter(), p.query("all_done") == "1")
	}
	if err != nil {
		return err
	}
	d["Column"] = c
	p.w.Header().Set("Content-Type", "text/html; charset=utf-8")
	p.w.Header().Set("Cache-Control", "private, no-store")
	return p.web.pages[p.view.Lang].ExecuteTemplate(p.w, "cards", d)
}

func (p *page) markdownPart() error {
	if err := p.web.auth.CheckForm(p.Request, p.Header.Get("X-CSRF-Token")); err != nil {
		return err
	}
	p.Body = http.MaxBytesReader(p.w, p.Body, 70<<10)
	p.w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, err := p.w.Write([]byte(p.html(p.FormValue("text"))))
	return err
}
