// Package app joins the parts of the tracker into one HTTP server and one worker.
package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/config"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/files"
	"go.akarpov.ru/goish/internal/githost"
	"go.akarpov.ru/goish/internal/httpapi"
	"go.akarpov.ru/goish/internal/live"
	"go.akarpov.ru/goish/internal/mailer"
	"go.akarpov.ru/goish/internal/mcpserver"
	"go.akarpov.ru/goish/internal/metrics"
	"go.akarpov.ru/goish/internal/push"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/source"
	"go.akarpov.ru/goish/internal/triage"
	"go.akarpov.ru/goish/internal/web"
	"go.akarpov.ru/goish/internal/worker"
)

type App struct {
	Config  config.Config
	Service *service.Service
	Store   *files.Store
	Log     *slog.Logger
	pool    *pgxpool.Pool
	hub     *live.Hub
	codex   *codex.Admin
	client  *codex.Client
	mail    *mailer.Mailer
	leaving atomic.Bool
}

func Open(ctx context.Context, cfg config.Config, log *slog.Logger) (*App, error) {
	pool, err := db.Open(ctx, cfg.DatabaseURL, int32(cfg.DatabaseConns), metrics.Tracer{})
	if err != nil {
		return nil, err
	}
	store, err := files.Open(cfg.DataDir)
	if err != nil {
		pool.Close()
		return nil, err
	}
	svc := service.New(pool, service.Options{
		Catalog:         githost.NewClient(cfg.GitURL, cfg.GitKey, cfg.HubKey),
		HookSetup:       githost.NewClient(cfg.GitURL, cfg.GitHooks, cfg.HubHooks),
		DefaultAssignee: cfg.DefaultAssignee,
		BaseURL:         cfg.BaseURL, ReportLimit: cfg.ReportLimit, CommentLimit: cfg.CommentLimit, StorageLimit: cfg.StorageLimit, CodexAvailable: cfg.Analyst != "",
		MailEnabled: cfg.Mail.SMTPHost != "", MailDomain: cfg.Mail.Domain, GiteaURL: cfg.GitURL, SecretKey: cfg.SecretKey,
	}, log, store)
	a := &App{Config: cfg, Service: svc, Store: store, Log: log, pool: pool, hub: live.NewHub(svc, log), client: codex.NewClient(cfg.Analyst, cfg.Shared)}
	a.codex = codex.NewAdmin(a.client, svc)
	if cfg.Mail.SMTPHost != "" {
		a.mail = mailer.New(svc, cfg.Mail, log)
	}
	return a, nil
}

func (a *App) Close() { a.pool.Close() }

func (a *App) providers() []web.Provider {
	c := a.Config
	var out []web.Provider
	if c.GitHub.ID != "" {
		out = append(out, web.Provider{ID: "github", Name: c.GitHub.Name, ClientID: c.GitHub.ID, Secret: c.GitHub.Secret, GitHub: c.GitHub.Issuer})
	}
	if c.Gitea.ID != "" {
		out = append(out, web.Provider{ID: "gitea", Name: c.Gitea.Name, ClientID: c.Gitea.ID, Secret: c.Gitea.Secret, Issuer: c.Gitea.Issuer})
	}
	if c.OIDC.ID != "" {
		out = append(out, web.Provider{ID: "oidc", Name: c.OIDC.Name, ClientID: c.OIDC.ID, Secret: c.OIDC.Secret, Issuer: c.OIDC.Issuer})
	}
	return out
}

// Handler builds the public router.
func (a *App) Handler() (http.Handler, error) {
	auth := authn.New(a.Service, a.Config.Proxies, a.Config.RequestLimit)
	api := httpapi.New(a.Service, auth, a.Store, a.hub, a.codex, a.Log)
	pages, err := web.New(a.Service, auth, api, a.codex, a.Store, web.Options{
		Providers: a.providers(), PushKey: a.Config.PushPublic, Mail: a.mail, GiteaURL: a.Config.GitURL, SecretKey: a.Config.SecretKey, HasMail: a.mail != nil,
	}, a.Log)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	pages.Mount(mux)
	mux.Handle("/api/v1/", api)
	tools := mcpserver.New(a.Service, auth, a.Log)
	mux.Handle("/mcp", tools.Handler())
	tools.Metadata(mux)
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", a.ready)
	return a.wrap(auth, mux), nil
}

// ready fails while the process drains, so a proxy stops sending new requests.
func (a *App) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	problem := ""
	switch {
	case a.leaving.Load():
		problem = "stopping"
	case a.pool.Ping(ctx) != nil:
		problem = "database"
	case a.Store.Check() != nil:
		problem = "storage"
	}
	if problem != "" {
		http.Error(w, problem, http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

// Serve runs until ctx ends, then lets open requests finish.
func (a *App) Serve(ctx context.Context) error {
	h, err := a.Handler()
	if err != nil {
		return err
	}
	metrics.Watch(a.Service)
	metrics.Gauges(a.Service, a.Config.DataDir)
	public := &http.Server{Addr: a.Config.Listen, Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
	inner := http.NewServeMux()
	inner.Handle("GET /metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}))
	private := &http.Server{Addr: a.Config.MetricsListen, Handler: inner, ReadHeaderTimeout: 5 * time.Second}
	streams, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	go live.Relay(streams, a.pool, a.Log)
	go a.hub.Run(streams)
	failed := make(chan error, 2)
	for _, s := range []*http.Server{public, private} {
		l, err := new(net.ListenConfig).Listen(ctx, "tcp", s.Addr)
		if err != nil {
			return err
		}
		go func() { failed <- s.Serve(l) }()
	}
	a.Log.Info("the tracker is ready", "address", a.Config.Listen, "url", a.Config.BaseURL)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	a.leaving.Store(true)
	stop()
	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.Config.Drain)
	defer cancel()
	return errors.Join(public.Shutdown(drain), private.Close())
}

// Work runs background jobs until ctx ends.
func (a *App) Work(ctx context.Context) {
	metrics.Watch(a.Service)
	git := githost.NewClient(a.Config.GitURL, a.Config.GitKey, a.Config.HubKey)
	agent := triage.New(a.Service, a.client, source.New(git), a.Log)
	agent.WebHosts = a.Config.WebHosts
	if a.Config.WebSearch {
		agent.Search = a.client.Search
	}
	w := &worker.Worker{Service: a.Service, Triage: agent, Codex: a.codex, Git: git, Mail: a.mail, Files: a.Store, Log: a.Log}
	if a.Config.PushPrivate != "" {
		w.Push = push.New(a.Service, a.Config.PushPublic, a.Config.PushPrivate, a.Config.Contact)
	}
	inner := http.NewServeMux()
	inner.Handle("GET /metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}))
	s := &http.Server{Addr: a.Config.MetricsListen, Handler: inner, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			a.Log.Warn("metrics of the worker are not available", "error", err)
		}
	}()
	defer s.Close()
	a.Log.Info("the worker is ready")
	w.Run(ctx)
}
