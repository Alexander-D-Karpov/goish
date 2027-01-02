package web

import (
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

type accountData struct {
	Section    string
	Me         db.User
	Providers  []Provider
	Identities map[string]db.Identity
	Sessions   []db.Session
	Current    uuid.UUID
	Tokens     []service.TokenView
	Grants     []db.ListGrantsRow
	Mail       bool
}

func (p *page) settings() error {
	d := accountData{Section: p.PathValue("section"), Me: *p.actor.User, Providers: p.web.opt.Providers, Mail: p.web.opt.HasMail, Identities: map[string]db.Identity{}}
	s := p.web.svc
	var err error
	switch d.Section {
	case "":
		d.Section = "profile"
	case "notifications":
	case "security":
		list, err := s.Queries().ListIdentities(p.ctx(), p.actor.User.ID)
		if err != nil {
			return err
		}
		for _, i := range list {
			d.Identities[i.Provider] = i
		}
		if d.Sessions, err = s.Sessions(p.ctx(), p.actor); err != nil {
			return err
		}
		if c := sessionOf(p); c != nil {
			d.Current = c.ID
		}
	case "tokens":
		if d.Tokens, err = s.Tokens(p.ctx(), p.actor); err == nil {
			d.Grants, err = s.Grants(p.ctx(), p.actor)
		}
	default:
		err = domain.ErrNotFound
	}
	if err != nil {
		return err
	}
	return p.render("settings", p.t("Settings"), d)
}

// access describes one row of the permission table: what reading and writing add.
type access struct {
	Name, Hint  string
	Read, Write []string
}

var accessRows = []access{
	{"Projects and boards", "Names, columns, labels, members", []string{service.ScopeProjectsRead}, []string{service.ScopeProjectsWrite}},
	{"Issues", "Read, create, edit, link, checklist", []string{service.ScopeIssuesRead}, []string{service.ScopeIssuesWrite}},
	{"Move and assign", "Change status and take work", nil, []string{service.ScopeIssuesMove, service.ScopeIssuesClaim}},
	{"Priority and estimate", "Set values with a reason", nil, []string{service.ScopeIssuesPriority, service.ScopeIssuesEstimate}},
	{"Comments", "Write in discussions", nil, []string{service.ScopeCommentsWrite}},
	{"Reports", "Send bug reports to public projects", nil, []string{service.ScopeReportsWrite}},
	{"Inbox", "Reports waiting for triage", []string{service.ScopeTriageRead}, []string{service.ScopeTriageWrite}},
	{"Releases", "Roadmap and release notes", nil, []string{service.ScopeReleasesWrite}},
	{"Analysis", "Codex results and reruns", []string{service.ScopeAnalysisRead}, []string{service.ScopeAnalysisRun}},
	{"Memory", "Decisions and conventions of projects", []string{service.ScopeMemoryRead}, []string{service.ScopeMemoryWrite}},
	{"My plan", "Your personal order", []string{service.ScopePlanRead}, []string{service.ScopePlanWrite}},
	{"My ideas", "Private notes", []string{service.ScopeIdeasRead}, []string{service.ScopeIdeasWrite}},
	{"Large changes", "Projects, conversions and batches, each needs your confirmation", nil, []string{service.ScopeProjectsCreate, service.ScopeIdeasConvert, service.ScopeIssuesBatch}},
}

func (p *page) token() error {
	projects, err := p.web.svc.Projects(p.ctx(), p.actor, "mine", "")
	if err != nil {
		return err
	}
	d := struct {
		Projects []service.ProjectView
		Rows     []access
		Edit     *service.TokenView
	}{Projects: projects, Rows: accessRows}
	if id := p.PathValue("id"); id != "" {
		list, err := p.web.svc.Tokens(p.ctx(), p.actor)
		if err != nil {
			return err
		}
		for i := range list {
			if list[i].ID.String() == id {
				d.Edit = &list[i]
			}
		}
		if d.Edit == nil {
			return domain.ErrNotFound
		}
	}
	return p.render("token", p.t("New token"), d)
}

func (p *page) sendEmail() error {
	if err := p.form(); err != nil {
		return err
	}
	if p.web.opt.Mail == nil {
		return domain.ErrUnavailable
	}
	address, secret, err := p.web.svc.StartEmail(p.ctx(), p.actor, p.PostForm.Get("email"))
	if err != nil {
		return err
	}
	if err := p.web.opt.Mail.Confirm(p.ctx(), p.view.Lang, address, secret); err != nil {
		p.web.log.WarnContext(p.ctx(), "confirmation letter was not sent", "error", err)
		return domain.ErrUnavailable.WithMessage("The letter was not sent, try again later")
	}
	return p.redirect("/settings/notifications?sent=1")
}

func (p *page) unlink() error {
	if err := p.form(); err != nil {
		return err
	}
	enabled := []string{}
	for _, l := range p.web.opt.Providers {
		enabled = append(enabled, l.ID)
	}
	if err := p.web.svc.UnlinkIdentity(p.ctx(), p.actor, p.PathValue("provider"), enabled); err != nil {
		return err
	}
	return p.redirect("/settings/security")
}

func (p *page) endSessions() error {
	if err := p.form(); err != nil {
		return err
	}
	if err := p.web.svc.EndOtherSessions(p.ctx(), p.actor, sessionOf(p).ID, p.PostForm.Get("tokens") == "1"); err != nil {
		return err
	}
	return p.redirect("/settings/security")
}

// form reads a small form and checks that it came from our own page.
func (p *page) form() error {
	p.Body = http.MaxBytesReader(p.w, p.Body, 1<<20)
	if err := p.ParseForm(); err != nil {
		return domain.ErrTooLarge
	}
	return p.web.auth.CheckForm(p.Request, p.PostForm.Get("_csrf"))
}

func (p *page) confirmEmail() error {
	if p.Method == http.MethodPost {
		if err := p.form(); err != nil {
			return err
		}
		if err := p.web.svc.ConfirmEmail(p.ctx(), p.actor, p.PostForm.Get("secret")); err != nil {
			return err
		}
		return p.redirect("/settings/notifications")
	}
	p.view.Bare = true
	return p.render("secret", p.t("Confirm the address"), map[string]string{"Kind": "mail", "Action": "/mail/confirm"})
}

// unfollow needs a second click, because mail scanners open every link.
func (p *page) unfollow() error {
	p.view.Bare = true
	d := map[string]string{"Token": p.PathValue("token"), "Key": ""}
	if p.Method == http.MethodPost {
		key, err := p.web.svc.Unfollow(p.ctx(), p.PathValue("token"))
		if err != nil {
			return err
		}
		d["Key"] = key
	}
	return p.render("unfollow", p.t("Stop following"), d)
}

func (p *page) invitation() error {
	p.view.Bare = true
	return p.render("secret", p.t("Invitation"), map[string]string{"Kind": "invite"})
}

func (p *page) confirmation() error {
	id, err := uuid.Parse(p.PathValue("id"))
	if err != nil {
		return domain.ErrNotFound
	}
	v, err := p.web.svc.Proposal(p.ctx(), p.actor, id)
	if err != nil {
		return err
	}
	var preview map[string]any
	_ = json.Unmarshal(v.Preview, &preview)
	return p.render("confirm", p.t("Confirm a change"), struct {
		service.Proposal
		Fields map[string]any
	}{v, preview})
}

type consentData struct {
	service.Authorize
	Projects []service.ProjectView
	Query    template.URL
}

func (p *page) authorize() error {
	q := p.URL.Query()
	in, known, err := p.web.svc.CheckAuthorize(p.ctx(), q)
	if err != nil {
		var o *service.OAuthError
		if errors.As(err, &o) && known {
			return p.leave(in, url.Values{"error": {o.Code}, "error_description": {o.Text}})
		}
		return &domain.Error{Code: "invalid_request", Status: http.StatusBadRequest, Message: "This application is not registered or sent a wrong request"}
	}
	if p.actor.User == nil {
		return p.redirect("/login?next=" + url.QueryEscape(p.URL.RequestURI()))
	}
	if p.Method == http.MethodPost {
		if err := p.form(); err != nil {
			return err
		}
		if p.PostForm.Get("decision") != "allow" {
			return p.leave(in, url.Values{"error": {"access_denied"}})
		}
		days, _ := strconv.Atoi(p.PostForm.Get("days"))
		code, err := p.web.svc.Approve(p.ctx(), p.actor, in, service.Consent{Projects: p.PostForm["projects"], Scopes: p.PostForm["scopes"], Days: days})
		if err != nil {
			return err
		}
		return p.leave(in, url.Values{"code": {code}})
	}
	projects, err := p.web.svc.Projects(p.ctx(), p.actor, "mine", "")
	if err != nil {
		return err
	}
	p.view.Bare = true
	return p.render("consent", p.t("Connect an application"), &consentData{in, projects, template.URL(p.URL.RawQuery)})
}

func (p *page) leave(in service.Authorize, v url.Values) error {
	u, err := url.Parse(in.Redirect)
	if err != nil {
		return domain.ErrInvalid
	}
	q := u.Query()
	for k := range v {
		q.Set(k, v.Get(k))
	}
	if in.State != "" {
		q.Set("state", in.State)
	}
	q.Set("iss", p.view.base)
	u.RawQuery = q.Encode()
	return p.redirect(u.String())
}

type chatStyle struct {
	Hue     string
	Labels  map[string]string
	Avatars map[string]string
}

// Resolve presentation data once per project, using the current viewer's access.
// A saved action may outlive a membership or refer to a project still being created.
func (p *page) chatStyles(messages []service.ChatMessage) map[string]chatStyle {
	styles := make(map[string]chatStyle)
	for _, m := range messages {
		for _, a := range m.Actions {
			key := a.Project
			if _, ok := styles[key]; ok || key == "" {
				continue
			}
			styles[key] = chatStyle{}
			x, err := p.web.svc.Allowed(p.ctx(), p.actor, key, service.ReadProject)
			if err != nil {
				continue
			}
			style := chatStyle{Hue: x.Project.Hue, Labels: map[string]string{}, Avatars: map[string]string{}}
			if labels, err := p.web.svc.Labels(p.ctx(), p.actor, key); err == nil {
				for _, l := range labels {
					style.Labels[l.Name] = l.Hue
				}
			}
			if x.Member {
				if members, err := p.web.svc.Members(p.ctx(), p.actor, key); err == nil {
					for _, u := range members {
						style.Avatars[u.Login] = u.ID.String()
					}
				}
			}
			styles[key] = style
		}
	}
	return styles
}

type chatData struct {
	Styles       map[string]chatStyle
	Planned      bool
	Planning     bool
	Latest       uuid.UUID
	Public       bool
	Threads      []db.ChatThread
	AgentThreads []db.ChatThread
	Thread       *db.ChatThread
	Messages     []service.ChatMessage
	Settings     service.CodexSettings
	Runs         map[uuid.UUID]service.RunView
	HTML         func(string) template.HTML
	Text         string
}

func (p *page) chat() error {
	s := p.web.svc
	d := chatData{Text: p.query("text"), HTML: p.html}
	var err error
	if d.Settings, err = s.CodexSettings(p.ctx()); err != nil {
		return err
	}
	if p.partial() == nil || p.wants("history") {
		if d.Threads, err = s.Threads(p.ctx(), p.actor, false); err != nil {
			return err
		}
		if d.AgentThreads, err = s.Threads(p.ctx(), p.actor, true); err != nil {
			return err
		}
	}
	if id := p.PathValue("thread"); id != "" {
		t, err := uuid.Parse(id)
		if err != nil {
			return domain.ErrNotFound
		}
		thread, list, err := s.Thread(p.ctx(), p.actor, t)
		if err != nil {
			return err
		}
		d.Thread, d.Messages = &thread, list
		d.Styles = p.chatStyles(list)
		d.Planning = thread.IdeaVersion > 0
		if d.Planning && len(list) > 0 {
			last := list[len(list)-1]
			d.Planned = last.Role == "codex" && len(last.Actions) > 0 && last.Actions[0].State == "done"
			if last.Role == "codex" && len(last.Actions) > 0 && last.Actions[0].State == "offered" {
				d.Latest = last.ID
				for _, act := range last.Actions {
					d.Public = d.Public || act.Careful
				}
			}
		}
		if d.Runs, err = s.ChatRuns(p.ctx(), p.actor, t); err != nil {
			return err
		}
	}
	return p.render("chat", "Codex", d)
}

func (p *page) codexSetup() error {
	o, err := p.web.codex.Overview(p.ctx(), p.actor)
	if err != nil {
		return err
	}
	usage, err := p.web.svc.CodexUsage(p.ctx(), p.actor, p.query("period"), p.query("from"), p.query("to"))
	if err != nil {
		return err
	}
	if o.Online {
		checked := p.web.now().UTC()
		o.Settings.CheckedAt = &checked
	}
	jobs, err := p.web.svc.Queries().ListFailedJobs(p.ctx())
	if err != nil {
		return err
	}
	return p.render("codex", p.t("Connection and limits"), struct {
		codex.Overview
		Usage service.Usage
		Jobs  []db.Job
	}{o, usage, jobs})
}

func (p *page) admin() error {
	users, err := p.web.svc.Users(p.ctx(), p.actor, p.query("q"))
	if err != nil {
		return err
	}
	clients, err := p.web.svc.OAuthClients(p.ctx(), p.actor)
	if err != nil {
		return err
	}
	return p.render("admin", p.t("People and limits"), struct {
		Users   []db.User
		Clients []service.OAuthClient
		Options service.Options
		Query   string
	}{users, clients, p.web.svc.Options(), p.query("q")})
}

func (p *page) changeClient() error {
	if err := p.form(); err != nil {
		return err
	}
	if id := p.PostForm.Get("remove"); id != "" {
		if err := p.web.svc.RemoveOAuthClient(p.ctx(), p.actor, id); err != nil {
			return err
		}
	} else if _, err := p.web.svc.AddOAuthClient(p.ctx(), p.actor, p.PostForm.Get("name"), strings.Fields(p.PostForm.Get("redirects"))); err != nil {
		return err
	}
	return p.redirect("/admin")
}

func (p *page) menu() error { return p.render("menu", p.t("Menu"), nil) }

func (p *page) docs() error {
	p.view.Bare = true
	p.view.Meta = Meta{Title: "goish API", Description: p.t("REST API and MCP for scripts and agents"), URL: p.view.base + "/docs/api", Image: p.view.base + "/og/goish.png", Index: true}
	return p.render("docs", "API", p.web.reference())
}

func (p *page) chatImage() error {
	id, e := uuid.Parse(p.PathValue("message"))
	n, err := strconv.Atoi(p.PathValue("position"))
	if err != nil || e != nil || n < 0 || n > 4 {
		return domain.ErrNotFound
	}
	mime, data, err := p.web.svc.ChatImage(p.ctx(), p.actor, id, n)
	if err != nil {
		return err
	}
	p.w.Header().Set("Cache-Control", "private, no-store")
	p.w.Header().Set("X-Content-Type-Options", "nosniff")
	p.w.Header().Set("Content-Type", mime)
	_, err = p.w.Write(data)
	return err
}
