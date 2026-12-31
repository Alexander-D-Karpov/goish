// Command goish is an issue tracker with a web interface, REST, MCP and Codex.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"go.akarpov.ru/goish/internal/app"
	"go.akarpov.ru/goish/internal/buildinfo"
	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/config"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/mcpserver"
	"go.akarpov.ru/goish/internal/push"
	"go.akarpov.ru/goish/internal/service"
)

type command struct {
	usage string
	run   func(ctx context.Context, args []string) error
}

func commands() map[string]command {
	return map[string]command{
		"serve":       {"serve                              start the web server", serve},
		"worker":      {"worker                             start background jobs", work},
		"analyst":     {"analyst                            start the Codex container", analyst},
		"migrate":     {"migrate up|down N|version          change the database schema", migrate},
		"admin":       {"admin grant LOGIN [--provider P --subject ID]   make a person an administrator", admin},
		"force-owner": {"force-owner KEY LOGIN REASON       give a project to another person", forceOwner},
		"oauth":       {"oauth list|add NAME URL...|remove ID   applications that may ask people for access", oauth},
		"push-keys":   {"push-keys                          print a new key pair for browser notifications", pushKeys},
		"mcp-stdio":   {"mcp-stdio [URL]                    connect a local agent, reads GOISH_TOKEN", stdio},
		"seed":        {"seed [--big]                       fill an empty database with demo data", seed},
		"bench":       {"bench [URL]                        measure the seeded tracker, reads GOISH_TOKEN", bench},
		"files":       {"files export|import --yes          stream attachments as a tar archive", filesCommand},
		"note-backup": {"note-backup                        record a finished backup for metrics", noteBackup},
		"end-access":  {"end-access --yes                   sign everyone out and revoke tokens after a restore", endAccess},
		"check":       {"check                              verify settings, database and storage", check},
		"healthcheck": {"healthcheck                        ask the local server if it is ready", health},
		"version":     {"version                            print the build", version},
	}
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level()}))
	slog.SetDefault(log)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	all := commands()
	name := "help"
	if len(os.Args) > 1 {
		name = os.Args[1]
	}
	c, ok := all[name]
	if !ok {
		help(os.Stderr, all)
		os.Exit(2)
	}
	if err := c.run(ctx, os.Args[2:]); err != nil {
		var e *domain.Error
		if errors.As(err, &e) {
			err = errors.New(e.Error())
		}
		fmt.Fprintln(os.Stderr, "goish:", err)
		os.Exit(1)
	}
}

func level() slog.Level {
	var l slog.Level
	_ = l.UnmarshalText([]byte(os.Getenv("GOISH_LOG")))
	return l
}

func help(w io.Writer, all map[string]command) {
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintln(w, "Usage: goish COMMAND")
	for _, n := range names {
		fmt.Fprintln(w, "  "+all[n].usage)
	}
}

func open(ctx context.Context) (*app.App, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return app.Open(ctx, cfg, slog.Default())
}

func serve(ctx context.Context, _ []string) error {
	a, err := open(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	return a.Serve(ctx)
}

func work(ctx context.Context, _ []string) error {
	a, err := open(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	a.Work(ctx)
	return nil
}

// analyst knows nothing about the database: it only gets a shared secret and a folder for the Codex sign-in.
func analyst(ctx context.Context, _ []string) error {
	secret := os.Getenv("GOISH_ANALYST_SECRET")
	if len(secret) < 32 {
		return errors.New("GOISH_ANALYST_SECRET needs at least 32 characters")
	}
	parallel, _ := strconv.Atoi(os.Getenv("GOISH_ANALYST_PARALLEL"))
	a, err := codex.NewAnalyst(env("GOISH_CODEX_BIN", "codex"), env("GOISH_CODEX_HOME", "/codex"), max(parallel, 2), slog.Default())
	if err != nil {
		return err
	}
	defer a.Close()
	s := &http.Server{Addr: env("GOISH_ANALYST_LISTEN", ":8090"), Handler: a.Handler(secret), ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- s.ListenAndServe() }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return s.Shutdown(stop)
	}
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func databaseURL() (string, error) {
	cfg, err := config.Load()
	if cfg.DatabaseURL == "" {
		return "", err
	}
	return cfg.DatabaseURL, nil
}

func migrate(_ context.Context, args []string) error {
	url, err := databaseURL()
	if err != nil {
		return err
	}
	switch {
	case len(args) == 1 && args[0] == "up":
		return db.Migrate(url, 0)
	case len(args) == 2 && args[0] == "down":
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 {
			return errors.New("give the number of steps")
		}
		return db.Migrate(url, -n)
	case len(args) == 1 && args[0] == "version":
		v, dirty, err := db.Version(url)
		if err == nil {
			fmt.Println(v, map[bool]string{true: "dirty", false: "clean"}[dirty])
		}
		return err
	}
	return errors.New("use migrate up, migrate down N or migrate version")
}

func admin(ctx context.Context, args []string) error {
	provider, subject, rest := "", "", []string{}
	for i := 0; i < len(args); i++ {
		if (args[i] == "--provider" || args[i] == "--subject") && i+1 < len(args) {
			if args[i] == "--provider" {
				provider = args[i+1]
			} else {
				subject = args[i+1]
			}
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	if len(rest) == 0 || rest[0] != "grant" || (len(rest) != 2 && subject == "") {
		return errors.New("use admin grant LOGIN after the person signed in once")
	}
	login := ""
	if len(rest) == 2 {
		login = rest[1]
	}
	a, err := open(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	u, err := a.Service.GrantAdmin(ctx, provider, subject, login)
	if err == nil {
		fmt.Println(u.Login, "is an administrator now")
	}
	return err
}

func forceOwner(ctx context.Context, args []string) error {
	if len(args) < 3 {
		return errors.New("use force-owner KEY LOGIN REASON")
	}
	a, err := open(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	return a.Service.ForceOwner(ctx, strings.ToUpper(args[0]), args[1], strings.Join(args[2:], " "))
}

func oauth(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	a, err := open(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	system := service.System()
	switch {
	case args[0] == "list":
		list, err := a.Service.OAuthClients(ctx, system)
		for _, c := range list {
			fmt.Println(c.ID, c.Name, strings.Join(c.Redirects, " "))
		}
		return err
	case args[0] == "add" && len(args) > 2:
		c, err := a.Service.AddOAuthClient(ctx, system, args[1], args[2:])
		if err == nil {
			fmt.Println(c.ID)
		}
		return err
	case args[0] == "remove" && len(args) == 2:
		return a.Service.RemoveOAuthClient(ctx, system, args[1])
	}
	return errors.New("use oauth list, oauth add NAME URL... or oauth remove ID")
}

func pushKeys(context.Context, []string) error {
	public, private, err := push.Keys()
	if err == nil {
		fmt.Printf("GOISH_PUSH_PUBLIC=%s\nGOISH_PUSH_PRIVATE=%s\n", public, private)
	}
	return err
}

func stdio(ctx context.Context, args []string) error {
	base := env("GOISH_URL", "https://issues.akarpov.ru")
	if len(args) > 0 {
		base = args[0]
	}
	token := os.Getenv("GOISH_TOKEN")
	if token == "" {
		return errors.New("GOISH_TOKEN is empty, create an MCP token in Settings")
	}
	return mcpserver.Stdio(ctx, strings.TrimRight(base, "/"), token, &mcp.StdioTransport{})
}

func check(ctx context.Context, _ []string) error {
	a, err := open(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	if err := a.Service.Pool().Ping(ctx); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	v, dirty, err := db.Version(a.Config.DatabaseURL)
	if err != nil || dirty {
		return fmt.Errorf("the schema is not clean at version %d: %w", v, err)
	}
	if err := a.Store.Check(); err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	on := func(ok bool) string { return map[bool]string{true: "on", false: "off"}[ok] }
	c := a.Config
	fmt.Printf("url        %s\nschema     %d\nstorage    %s\ngithub     %s\ngitea      %s\noidc       %s\ncodex      %s\npush       %s\nmail out   %s\nmail in    %s\n",
		c.BaseURL, v, filepath.Clean(c.DataDir), on(c.GitHub.ID != ""), on(c.Gitea.ID != ""), on(c.OIDC.ID != ""), on(c.Analyst != ""), on(c.PushPublic != ""), on(c.Mail.SMTPHost != ""), on(c.Mail.IMAPHost != ""))
	return nil
}

func health(ctx context.Context, _ []string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	target := env("GOISH_HEALTH_URL", "http://127.0.0.1:8080/readyz")
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", target, res.StatusCode)
	}
	return nil
}

func version(context.Context, []string) error {
	fmt.Println("goish", buildinfo.Version, buildinfo.Commit, buildinfo.Date)
	return nil
}
