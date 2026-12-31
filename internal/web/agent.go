package web

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

type memoryGroup struct {
	Kind string
	List []service.Memory
}

type memoryMonth struct {
	At   time.Time
	List []service.Memory
}

type memoryData struct {
	Filter  service.MemoryFilter
	View    string
	Groups  []memoryGroup
	Months  []memoryMonth
	Count   int
	Numbers service.MemoryNumbers
	Kinds   []string
	Edit    bool
	Manage  bool
}

func (p *page) memories() error {
	x, err := p.project("memory", service.ReadMemory)
	if err != nil {
		return err
	}
	key := x.Project.Key
	d := memoryData{Filter: service.MemoryFilter{Search: strings.TrimSpace(p.query("q")), Kind: p.query("kind"), State: p.query("state")}, View: p.query("view"), Kinds: service.MemoryKinds, Edit: x.Can(service.WriteMemory), Manage: x.Can(service.ManageMemory)}
	if d.View == "time" && d.Filter.State == "" {
		d.Filter.State = "all"
	}
	list, err := p.web.svc.Memories(p.ctx(), p.actor, key, d.Filter)
	if err != nil {
		return err
	}
	if d.Numbers, err = p.web.svc.MemoryNumbers(p.ctx(), p.actor, key); err != nil {
		return err
	}
	d.Count = len(list)
	switch {
	case d.View == "time":
		d.Months = months(list)
	case d.Filter.Search != "":
		d.Groups = []memoryGroup{{"", list}}
	default:
		for _, k := range d.Kinds {
			g := memoryGroup{Kind: k}
			for _, m := range list {
				if m.Kind == k {
					g.List = append(g.List, m)
				}
			}
			d.Groups = append(d.Groups, g)
		}
	}
	return p.render("memory", x.Project.Name, d)
}

func months(list []service.Memory) []memoryMonth {
	slices.SortStableFunc(list, func(a, b service.Memory) int { return b.DecidedAt.Compare(a.DecidedAt) })
	var out []memoryMonth
	for _, m := range list {
		if n := len(out); n == 0 || out[n-1].At.Format("2006-01") != m.DecidedAt.Format("2006-01") {
			out = append(out, memoryMonth{At: m.DecidedAt})
		}
		out[len(out)-1].List = append(out[len(out)-1].List, m)
	}
	return out
}

func (p *page) memoryEntry() error {
	x, err := p.project("memory", service.ReadMemory)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(p.PathValue("id"))
	if err != nil {
		return domain.ErrNotFound
	}
	m, _, err := p.web.svc.Memory(p.ctx(), p.actor, id)
	if err != nil {
		return err
	}
	if m.Project != x.Project.Key {
		return domain.ErrNotFound
	}
	return p.render("memory-entry", m.Title, struct {
		service.MemoryDetail
		Kinds  []string
		Edit   bool
		Manage bool
	}{m, service.MemoryKinds, x.Can(service.WriteMemory), x.Can(service.ManageMemory)})
}

// agentRuns is the feed of what the agent does now and did before.
func (p *page) agentRuns() error {
	key := strings.ToUpper(p.query("project"))
	runs, err := p.web.svc.Runs(p.ctx(), p.actor, key, 40)
	if err != nil {
		return err
	}
	return p.render("agent-runs", p.t("What the agent does"), struct {
		Runs []service.RunView
		Key  string
	}{runs, key})
}

// brief is plain text, so a script, a terminal and the copy button all get the same thing.
func (p *page) brief() error {
	text, err := p.web.svc.Brief(p.ctx(), p.actor, p.PathValue("ref"))
	if err != nil {
		return err
	}
	h := p.w.Header()
	h.Set("Content-Type", "text/markdown; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	p.w.WriteHeader(http.StatusOK)
	_, err = io.WriteString(p.w, text)
	return err
}

// loadAgent adds what only the team sees next to an issue: the work of the agent and the decisions behind it.
func (p *page) loadAgent(d *issueData, x service.Access) (err error) {
	if !x.Can(service.ReadMemory) {
		return nil
	}
	if d.Runs, err = p.web.svc.IssueRuns(p.ctx(), p.actor, d.Key(), 5); err != nil {
		return err
	}
	d.Mind, err = p.web.svc.IssueMemory(p.ctx(), p.actor, d.Key())
	return err
}

// memoryLink opens an entry whose project the caller does not name.
func (p *page) memoryLink() error {
	id, err := uuid.Parse(p.PathValue("id"))
	if err != nil {
		return domain.ErrNotFound
	}
	m, _, err := p.web.svc.Memory(p.ctx(), p.actor, id)
	if err != nil {
		return err
	}
	return p.redirect("/p/" + m.Project + "/memory/" + m.ID.String())
}
