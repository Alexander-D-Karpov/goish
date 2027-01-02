// Package web renders pages on the server; scripts only patch what changed.
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/files"
	"go.akarpov.ru/goish/internal/httpapi"
	"go.akarpov.ru/goish/internal/i18n"
	"go.akarpov.ru/goish/internal/mailer"
	"go.akarpov.ru/goish/internal/markdown"
	"go.akarpov.ru/goish/internal/service"
)

type Options struct {
	Providers   []Provider
	PushKey     string
	Mail        *mailer.Mailer
	GiteaURL    string
	SecretKey   []byte
	HasMail     bool
	AnalystHost string
}

type Web struct {
	svc    *service.Service
	auth   *authn.Auth
	api    *httpapi.API
	codex  *codex.Admin
	store  *files.Store
	md     *markdown.Renderer
	log    *slog.Logger
	opt    Options
	assets *Assets
	pages  map[string]*template.Template
	now    func() time.Time
	avatar *http.Client
	logins map[string]*login
	docsCache
}

func New(svc *service.Service, auth *authn.Auth, api *httpapi.API, cx *codex.Admin, store *files.Store, opt Options, log *slog.Logger) (*Web, error) {
	assets, err := loadAssets()
	if err != nil {
		return nil, err
	}
	w := &Web{svc: svc, auth: auth, api: api, codex: cx, store: store, md: markdown.New(svc.BaseURL()), log: log, opt: opt, assets: assets, now: time.Now, pages: map[string]*template.Template{}, avatar: avatarClient(), logins: map[string]*login{}}
	for _, p := range opt.Providers {
		w.logins[p.ID] = newLogin(p, svc.BaseURL())
	}
	for _, lang := range []string{"en", "ru"} {
		t, err := template.New("").Funcs(functions(lang, assets, func() time.Time { return w.now() })).ParseFS(templateFS, "templates/*.html")
		if err != nil {
			return nil, err
		}
		w.pages[lang] = t
	}
	return w, nil
}

// View is what every template sees; Data belongs to one page.
type View struct {
	Name     string
	Title    string
	Lang     string
	Theme    string
	Nonce    string
	CSRF     string
	Path     string
	Here     string
	User     *Person
	Counters service.Counters
	Pinned   []service.ProjectView
	Project  *Project
	Meta     Meta
	PushKey  string
	Data     any
	Bare     bool
	base     string
}

// CurrentPinned reports whether the open project is already in the sidebar.
func (v View) CurrentPinned() bool {
	for _, p := range v.Pinned {
		if v.Project != nil && p.Key == v.Project.Key {
			return true
		}
	}
	return false
}
func (v View) Quiet() bool { return v.Project != nil && v.Name != "inbox" }

func (v View) Base() string { return v.base }

type Person struct {
	service.Actor
	ID        string
	Login     string
	Name      string
	Admin     bool
	Create    bool
	Chat      bool
	Shortcuts bool
}

type Project struct {
	service.ProjectView
	Access service.Access
	Tab    string
	Repo   string
	Host   string
}

func (p Project) CanEdit() bool        { return p.Access.Can(service.EditIssue) }
func (p Project) CanMove() bool        { return p.Access.Can(service.MoveIssue) }
func (p Project) CanTriage() bool      { return p.Access.Can(service.Triage) }
func (p Project) CanConfigure() bool   { return p.Access.Can(service.Configure) }
func (p Project) CanOwn() bool         { return p.Access.Can(service.Administer) }
func (p Project) CanReport() bool      { return p.Access.Can(service.Report) }
func (p Project) CanRelease() bool     { return p.Access.Can(service.ManageReleases) }
func (p Project) CanSeeSettings() bool { return p.Access.Role >= domain.RoleMaintainer }
func (p Project) Member() bool         { return p.Access.Member }

// Meta fills link previews; closed pages keep the neutral default.
type Meta struct {
	Title       string
	Description string
	Image       string
	URL         string
	Index       bool
}

// page is one request on its way to HTML.
type page struct {
	started time.Time
	*http.Request
	w     http.ResponseWriter
	web   *Web
	actor *service.Actor
	view  View
}

func (p *page) ctx() context.Context { return p.Request.Context() }

func (p *page) query(name string) string { return p.URL.Query().Get(name) }

func (p *page) t(key string, args ...any) string { return i18n.T(p.view.Lang, key, args...) }

type handler func(*page) error

func nonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

// handle prepares the common part of a page; "signed" sends guests to the sign-in page first.
func (s *Web) handle(signed bool, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		r, err := s.auth.Browser(r)
		p := &page{started: started, Request: r, w: w, web: s, actor: service.Guest()}
		if a := authn.Actor(r.Context()); a != nil {
			p.actor = a
		}
		p.view = View{Lang: httpapi.Lang(r), Theme: "system", Nonce: nonce(), Path: r.URL.Path, Here: r.URL.RequestURI(), PushKey: s.opt.PushKey, base: s.svc.BaseURL()}
		p.view.Meta = Meta{Title: "goish", Description: p.t("Sign in to open this page"), URL: s.svc.BaseURL() + r.URL.Path, Image: s.svc.BaseURL() + "/og/goish.png"}
		if err == nil {
			err = s.auth.Limit(r)
		}
		if err == nil {
			err = p.load()
		}
		if err == nil && signed && p.actor.User == nil {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		if err == nil {
			err = h(p)
		}
		if err != nil {
			p.fail(err)
		}
	}
}

func (p *page) load() error {
	u := p.actor.User
	if u == nil {
		return nil
	}
	p.view.Theme = u.Theme
	p.view.User = &Person{ID: u.ID.String(), Login: u.Login, Name: u.Name, Admin: u.IsAdmin, Create: u.CanCreate || u.IsAdmin, Chat: u.CanChat || u.IsAdmin, Shortcuts: u.Shortcuts}
	if s := authn.Session(p.ctx()); s != nil {
		p.view.CSRF = s.Csrf
	}
	if p.partial() != nil && !p.wants("side") && !(p.wants("tabs") && strings.HasPrefix(p.URL.Path, "/inbox")) {
		return nil
	}
	var err error
	if p.view.Counters, err = p.web.svc.Counters(p.ctx(), p.actor); err != nil {
		return err
	}
	p.view.Pinned, err = p.web.svc.Pinned(p.ctx(), p.actor)
	return err
}

// project loads the project of the page and checks one permission.
func (p *page) project(tab string, perm service.Perm) (service.Access, error) {
	key := strings.ToUpper(p.PathValue("key"))
	x, err := p.web.svc.Allowed(p.ctx(), p.actor, key, perm)
	if err != nil {
		return x, err
	}
	v, err := p.web.svc.ProjectView(p.ctx(), p.actor, key)
	if err != nil {
		return x, err
	}
	p.view.Project = &Project{ProjectView: v, Access: x, Tab: tab}
	repos, err := p.web.svc.Repositories(p.ctx(), p.actor, key)
	for _, r := range repos {
		if r.Main {
			p.view.Project.Repo, p.view.Project.Host = r.URL, r.Provider
		}
	}
	if v.Visibility == "public" {
		p.view.Meta = Meta{Title: v.Name, Description: domain.Shorten(markdown.Excerpt(v.Description, 200), 200), URL: p.view.base + "/p/" + v.Key, Image: p.view.base + "/og/p/" + v.Key + ".png", Index: true}
		if p.view.Meta.Description == "" {
			p.view.Meta.Description = p.t("Report a bug or follow what is being fixed")
		}
	}
	return x, err
}

// partial lists fragments that the script asked for instead of the whole page.
func (p *page) partial() []string {
	h := p.Header.Get("X-Part")
	if h == "" {
		return nil
	}
	return strings.Split(h, ",")
}

func (p *page) wants(part string) bool {
	for _, n := range p.partial() {
		if n == part {
			return true
		}
	}
	return false
}

func (p *page) render(name, title string, data any) error {
	p.view.Name, p.view.Title, p.view.Data = name, title, data
	return p.write(http.StatusOK, name)
}

func (p *page) write(status int, name string) error {
	render := time.Now()
	var b bytes.Buffer
	t := p.web.pages[p.view.Lang]
	if parts := p.partial(); parts != nil && status == http.StatusOK {
		for _, part := range parts {
			tmpl := t.Lookup(name + "/" + part)
			if tmpl == nil {
				tmpl = t.Lookup("part/" + part)
			}
			if tmpl == nil {
				return domain.ErrNotFound
			}
			if err := tmpl.Execute(&b, p.view); err != nil {
				return err
			}
			// Keep mobile navigation in sync with the sidebar on every partial update.
			if part == "side" {
				if err := t.ExecuteTemplate(&b, "tabbar", p.view); err != nil {
					return err
				}
			}
		}
	} else {
		body := t.Lookup(name)
		if body == nil {
			return fmt.Errorf("no template %s", name)
		}
		var inner bytes.Buffer
		if err := body.Execute(&inner, p.view); err != nil {
			return err
		}
		shell := "layout"
		if p.view.Bare {
			shell = "bare"
		}
		if err := t.ExecuteTemplate(&b, shell, struct {
			View
			Body template.HTML
		}{p.view, template.HTML(inner.String())}); err != nil {
			return err
		}
	}
	h := p.w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Vary", "Cookie, X-Part, Accept-Language")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'nonce-"+p.view.Nonce+"'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; manifest-src 'self'; worker-src 'self'; form-action 'self'"+p.formTargets()+"; base-uri 'none'; frame-ancestors 'none'")
	if p.partial() == nil {
		// Let the browser start the render-blocking stylesheet as soon as headers arrive.
		h.Add("Link", "<"+p.web.assets.URL("css/app.css")+">; rel=preload; as=style")
	}
	if !p.started.IsZero() {
		end := time.Now()
		h.Set("Server-Timing", fmt.Sprintf("app;dur=%.2f, render;dur=%.2f", end.Sub(p.started).Seconds()*1000, end.Sub(render).Seconds()*1000))
	}
	p.w.WriteHeader(status)
	_, _ = p.w.Write(b.Bytes())
	return nil
}

// formTargets lets the consent form return to the application that asked.
func (p *page) formTargets() string {
	if d, ok := p.view.Data.(*consentData); ok {
		if u, err := url.Parse(d.Redirect); err == nil {
			return " " + u.Scheme + "://" + u.Host
		}
	}
	return ""
}

type problemData struct {
	Status  int
	Message string
	Guest   bool
	Back    string
}

func (p *page) fail(err error) {
	var to moved
	if errors.As(err, &to) {
		http.Redirect(p.w, p.Request, string(to), http.StatusMovedPermanently)
		return
	}
	e := domain.AsError(err)
	if e.Status >= 500 && p.ctx().Err() == nil {
		p.web.log.ErrorContext(p.ctx(), "page failed", "request_id", authn.RequestID(p.ctx()), "error", err)
	}
	status := e.Status
	if status == http.StatusUnauthorized && p.Method == http.MethodGet && p.partial() == nil {
		http.Redirect(p.w, p.Request, "/login?next="+url.QueryEscape(p.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	if p.partial() != nil {
		http.Error(p.w, p.t(e.Message, e.Args...), status)
		return
	}
	back := "/"
	if ref, err := url.Parse(p.Referer()); err == nil && strings.HasPrefix(p.view.base, ref.Scheme+"://"+ref.Host) && ref.Path != "" {
		back = ref.RequestURI()
	}
	p.view.Project, p.view.Meta.Index = nil, false
	p.view.Name, p.view.Title = "problem", p.t(e.Message, e.Args...)
	p.view.Data = problemData{Status: status, Message: p.t(e.Message, e.Args...), Guest: p.actor.User == nil, Back: back}
	if err := p.write(status, "problem"); err != nil {
		p.web.log.ErrorContext(p.ctx(), "error page failed", "error", err)
		http.Error(p.w, "error", http.StatusInternalServerError)
	}
}

// html renders Markdown with links to issues the reader may open.
func (p *page) html(source string) template.HTML {
	return p.web.md.HTML(source, func(refs []domain.Ref) map[string]markdown.Link {
		rows, err := p.web.svc.ResolveRefs(p.ctx(), p.actor, refs)
		if err != nil {
			return nil
		}
		out := map[string]markdown.Link{}
		for k, r := range rows {
			out[k] = markdown.Link{Title: r.Title, Closed: r.Closed}
		}
		return out
	})
}

func (p *page) redirect(to string) error {
	http.Redirect(p.w, p.Request, to, http.StatusSeeOther)
	return nil
}

// local keeps redirects inside the tracker.
func local(next string) string {
	u, err := url.Parse(next)
	if err != nil || u.Host != "" || u.Scheme != "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, "\\") {
		return "/"
	}
	return next
}
