package web

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/githost"
	"go.akarpov.ru/goish/internal/metrics"
	skill "go.akarpov.ru/goish/skills/goish"
)

// Mount adds every page to the common router.
func (s *Web) Mount(mux *http.ServeMux) {
	open := func(path string, h handler) { mux.HandleFunc("GET "+path, s.handle(false, h)) }
	signed := func(path string, h handler) { mux.HandleFunc("GET "+path, s.handle(true, h)) }
	post := func(path string, h handler) { mux.HandleFunc("POST "+path, s.handle(true, h)) }

	open("/{$}", (*page).home)
	open("/catalog", (*page).catalog)
	open("/search", (*page).search)
	open("/docs/api", (*page).docs)
	mux.HandleFunc("GET /docs/agents/goish/SKILL.md", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = io.WriteString(w, strings.ReplaceAll(skill.Instructions, "https://issues.akarpov.ru", s.svc.BaseURL()))
	})
	open("/login", (*page).login)
	open("/auth/{provider}/start", (*page).startLogin)
	open("/auth/{provider}/callback", (*page).finishLogin)
	mux.HandleFunc("POST /auth/logout", s.handle(true, (*page).logout))

	signed("/assigned", (*page).assigned)
	signed("/all", func(p *page) error { return p.plan("projects") })
	signed("/issues", (*page).issues)
	signed("/inbox", (*page).inbox)
	signed("/inbox/notifications", (*page).notifications)
	signed("/inbox/held", (*page).held)
	signed("/inbox/{ref}", (*page).inbox)
	signed("/ideas", (*page).ideas)
	post("/ideas/plan", (*page).planIdea)
	post("/ideas/{id}/plan", (*page).planIdea)
	post("/codex/{thread}/plan", (*page).commitPlan)
	signed("/ideas/{id}", (*page).idea)
	signed("/ideas/{id}/convert", (*page).idea)
	signed("/favorites", (*page).favorites)
	signed("/new", (*page).newIssue)
	signed("/menu", (*page).menu)

	signed("/projects", (*page).projects)
	signed("/projects/new", (*page).newProject)
	open("/p/{key}", (*page).projectHome)
	open("/p/{key}/board", (*page).projectBoard)
	open("/p/{key}/issues", (*page).projectIssues)
	open("/p/{key}/roadmap", (*page).roadmap)
	open("/p/{key}/releases", (*page).releases)
	open("/p/{key}/releases/{id}", (*page).release)
	open("/p/{key}/report", (*page).report)
	signed("/p/{key}/sent", (*page).reportSent)
	signed("/p/{key}/members", (*page).members)
	signed("/p/{key}/settings", (*page).projectSettings)
	signed("/p/{key}/settings/{section}", (*page).projectSettings)
	open("/i/{ref}", (*page).issue)
	open("/i/{ref}/history", (*page).history)
	open("/i/{ref}/brief.md", (*page).brief)
	signed("/memory/{id}", (*page).memoryLink)
	signed("/p/{key}/memory", (*page).memories)
	signed("/p/{key}/memory/{id}", (*page).memoryEntry)

	signed("/settings", (*page).settings)
	signed("/settings/tokens/new", (*page).token)
	signed("/settings/tokens/{id}", (*page).token)
	signed("/settings/{section}", (*page).settings)
	post("/settings/email", (*page).sendEmail)
	post("/settings/unlink/{provider}", (*page).unlink)
	post("/settings/sessions", (*page).endSessions)
	signed("/codex", (*page).chat)
	signed("/codex/setup", (*page).codexSetup)
	signed("/codex/activity", (*page).agentRuns)
	signed("/codex/images/{message}/{position}", (*page).chatImage)
	signed("/codex/{thread}", (*page).chat)
	signed("/admin", (*page).admin)
	post("/admin/clients", (*page).changeClient)
	signed("/confirm/{id}", (*page).confirmation)
	signed("/invite", (*page).invitation)
	signed("/mail/confirm", (*page).confirmEmail)
	post("/mail/confirm", (*page).confirmEmail)
	open("/mail/off/{token}", (*page).unfollow)
	mux.HandleFunc("POST /mail/off/{token}", s.handle(false, (*page).unfollow))
	open("/oauth/authorize", (*page).authorize)
	mux.HandleFunc("POST /oauth/authorize", s.handle(true, (*page).authorize))

	open("/parts/card/{id}", (*page).cardPart)
	open("/parts/column/{id}", (*page).columnPart)
	post("/parts/markdown", (*page).markdownPart)
	post("/do/{method}/{path...}", (*page).do)

	mux.HandleFunc("GET /files/{id}", s.file)
	post("/p/{key}/logo", (*page).saveLogo)
	mux.HandleFunc("GET /logo/{key}", s.serveLogo)
	mux.HandleFunc("GET /avatar/{id}", s.serveAvatar)
	mux.HandleFunc("GET /og/{kind}/{name}", s.preview)
	mux.HandleFunc("GET /og/{name}", s.preview)
	mux.HandleFunc("POST /hooks/{provider}/{id}", s.hook)
	mux.Handle("GET /assets/", s.assets)
	s.statics(mux)
	mux.HandleFunc("/", s.handle(false, func(*page) error { return domain.ErrNotFound }))
}

func (s *Web) statics(mux *http.ServeMux) {
	send := func(path, kind, body string) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Cache-Control", "public, max-age=3600")
			if path == "/manifest.webmanifest" || path == "/sw.js" {
				w.Header().Set("Cache-Control", "no-cache")
			}
			sum := sha256.Sum256([]byte(body))
			w.Header().Set("ETag", fmt.Sprintf(`W/"%x"`, sum[:12]))
			http.ServeContent(w, r, "", time.Time{}, strings.NewReader(body))
		})
	}
	send("/robots.txt", "text/plain; charset=utf-8", "User-agent: *\nDisallow: /api/\nDisallow: /do/\nDisallow: /auth/\nDisallow: /login\nDisallow: /search\nDisallow: /parts/\n")
	send("/manifest.webmanifest", "application/manifest+json", `{"name":"goish","short_name":"goish","start_url":"/","display":"standalone","background_color":"#131417","theme_color":"#131417","icons":[{"src":"`+s.assets.URL("img/icon-192.png")+`","sizes":"192x192","type":"image/png","purpose":"any"},{"src":"`+s.assets.URL("img/icon-512.png")+`","sizes":"512x512","type":"image/png","purpose":"any maskable"}]}`)
	send("/sw.js", "text/javascript; charset=utf-8", strings.ReplaceAll(string(s.assets.raw("js/sw.js")), "ICON", s.assets.URL("img/icon-192.png")))
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, s.assets.URL("img/icon.svg"), http.StatusFound)
	})
}

func (s *Web) file(w http.ResponseWriter, r *http.Request) {
	r, err := s.auth.Browser(r)
	if err == nil {
		err = s.auth.Limit(r)
	}
	if err != nil {
		s.api.Fail(w, r, err)
		return
	}
	s.api.Download(w, r)
}

const maxHook = 5 << 20

// hook checks the signature over the raw body before anything reads it.
func (s *Web) hook(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	if provider != "github" && provider != "gitea" {
		http.NotFound(w, r)
		return
	}
	reply := func(status int, result string) {
		metrics.Git.WithLabelValues(provider, result).Inc()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, result+"\n")
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		reply(http.StatusNotFound, "unknown")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHook))
	if err != nil {
		reply(http.StatusRequestEntityTooLarge, "too_large")
		return
	}
	_, secret, err := s.svc.HookSecret(r.Context(), id, provider)
	if err != nil {
		reply(http.StatusNotFound, "unknown")
		return
	}
	if err := githost.Verify(provider, r.Header, body, secret); err != nil {
		reply(http.StatusUnauthorized, "bad_signature")
		return
	}
	e, err := githost.Parse(provider, r.Header, body)
	if errors.Is(err, githost.ErrIgnored) {
		reply(http.StatusOK, "ignored")
		return
	}
	if err != nil {
		reply(http.StatusBadRequest, "bad_payload")
		return
	}
	switch err := s.svc.GitEvent(r.Context(), id, e); {
	case err == nil:
		reply(http.StatusAccepted, "accepted")
	case errors.Is(err, domain.ErrNotFound):
		reply(http.StatusNotFound, "unknown")
	default:
		s.log.ErrorContext(r.Context(), "webhook failed", "request_id", authn.RequestID(r.Context()), "repository", id, "error", err)
		reply(http.StatusInternalServerError, "failed")
	}
}
