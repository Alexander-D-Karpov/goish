// Package config reads and checks the environment once at startup.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Provider struct {
	ID     string
	Secret string
	Issuer string
	Name   string
}

type Mail struct {
	SMTPHost     string
	SMTPPort     int
	IMAPHost     string
	IMAPPort     int
	User         string
	Password     string
	From         string
	Domain       string
	Mailbox      string
	Subaddress   bool
	TrustedHosts []string
}

type Config struct {
	Listen          string
	MetricsListen   string
	DefaultAssignee string
	BaseURL         string
	DatabaseURL     string
	DatabaseConns   int
	DataDir         string
	SecretKey       []byte
	Dev             bool
	Proxies         []netip.Prefix

	GitHub    Provider
	Gitea     Provider
	OIDC      Provider
	GitURL    string
	GitKey    string
	HubKey    string
	HubHooks  string
	GitHooks  string
	WebSearch bool
	WebHosts  []string
	Analyst   string
	Shared    string

	PushPublic  string
	PushPrivate string
	Contact     string

	Mail         Mail
	ReportLimit  int
	CommentLimit int
	RequestLimit int
	StorageLimit int64
	Drain        time.Duration
}

type reader struct{ errs []error }

func (r *reader) str(name, fallback string) string {
	if file := os.Getenv(name + "_FILE"); file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			r.errs = append(r.errs, fmt.Errorf("%s_FILE cannot be read", name))
		}
		return strings.TrimSpace(string(b))
	}
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func (r *reader) num(name string, fallback int) int {
	v := r.str(name, "")
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		r.errs = append(r.errs, fmt.Errorf("%s must be a positive number", name))
	}
	return n
}

func (r *reader) list(name string) []string {
	return strings.FieldsFunc(r.str(name, ""), func(c rune) bool { return c == ',' || c == ' ' })
}

func (r *reader) fail(format string, args ...any) {
	r.errs = append(r.errs, fmt.Errorf(format, args...))
}

func (r *reader) provider(prefix, issuer, name string) Provider {
	p := Provider{ID: r.str(prefix+"_CLIENT_ID", ""), Secret: r.str(prefix+"_CLIENT_SECRET", ""), Issuer: strings.TrimRight(r.str(prefix+"_ISSUER", issuer), "/"), Name: r.str(prefix+"_NAME", name)}
	if (p.ID == "") != (p.Secret == "") {
		r.fail("%s_CLIENT_ID and %s_CLIENT_SECRET go together", prefix, prefix)
	}
	return p
}

// Load never puts a secret value into an error.
func Load() (Config, error) {
	r := &reader{}
	c := Config{
		DefaultAssignee: r.str("GOISH_DEFAULT_ASSIGNEE", ""),
		Listen:          r.str("GOISH_LISTEN", ":8080"), MetricsListen: r.str("GOISH_METRICS_LISTEN", ":9090"), BaseURL: strings.TrimRight(r.str("GOISH_URL", "http://localhost:8080"), "/"),
		DatabaseURL: r.str("GOISH_DATABASE_URL", ""), DatabaseConns: r.num("GOISH_DATABASE_CONNS", 20), DataDir: r.str("GOISH_DATA", "data"), SecretKey: []byte(r.str("GOISH_SECRET_KEY", "")), Dev: r.str("GOISH_DEV", "") == "1",
		HubHooks: r.str("GOISH_GITHUB_HOOK_TOKEN", ""), GitHooks: r.str("GOISH_GITEA_HOOK_TOKEN", ""),
		GitURL: strings.TrimRight(r.str("GOISH_GITEA_URL", "https://git.akarpov.ru"), "/"), GitKey: r.str("GOISH_GITEA_TOKEN", ""), HubKey: r.str("GOISH_GITHUB_TOKEN", ""),
		WebHosts:  r.list("GOISH_WEB_HOSTS"),
		WebSearch: r.str("GOISH_WEB_SEARCH", "0") == "1",
		Analyst:   strings.TrimRight(r.str("GOISH_ANALYST_URL", ""), "/"), Shared: r.str("GOISH_ANALYST_SECRET", ""),
		PushPublic: r.str("GOISH_PUSH_PUBLIC", ""), PushPrivate: r.str("GOISH_PUSH_PRIVATE", ""), Contact: r.str("GOISH_CONTACT", ""),
		ReportLimit: r.num("GOISH_REPORT_LIMIT", 5), CommentLimit: r.num("GOISH_COMMENT_LIMIT", 30), RequestLimit: r.num("GOISH_REQUEST_LIMIT", 300), StorageLimit: int64(r.num("GOISH_STORAGE_MB", 1024)) << 20,
		Drain: time.Duration(r.num("GOISH_DRAIN_SECONDS", 20)) * time.Second,
	}
	c.GitHub = r.provider("GOISH_GITHUB", "https://github.com", "GitHub")
	c.Gitea = r.provider("GOISH_GITEA", c.GitURL, "Gitea")
	c.OIDC = r.provider("GOISH_OIDC", "", "auth.akarpov.ru")
	c.Mail = Mail{SMTPHost: r.str("GOISH_SMTP_HOST", ""), SMTPPort: r.num("GOISH_SMTP_PORT", 465), IMAPHost: r.str("GOISH_IMAP_HOST", ""), IMAPPort: r.num("GOISH_IMAP_PORT", 993), User: r.str("GOISH_MAIL_USER", ""), Password: r.str("GOISH_MAIL_PASSWORD", ""),
		From: r.str("GOISH_MAIL_FROM", ""), Domain: r.str("GOISH_MAIL_DOMAIN", ""), Mailbox: r.str("GOISH_MAIL_BOX", "INBOX"), Subaddress: r.str("GOISH_MAIL_PLUS", "1") == "1", TrustedHosts: r.list("GOISH_MAIL_TRUSTED")}
	for _, p := range r.list("GOISH_TRUSTED_PROXIES") {
		prefix, err := netip.ParsePrefix(p)
		if err != nil {
			r.fail("GOISH_TRUSTED_PROXIES has a wrong network %q", p)
			continue
		}
		c.Proxies = append(c.Proxies, prefix)
	}
	c.check(r)
	return c, errors.Join(r.errs...)
}

func (c Config) check(r *reader) {
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Host == "" || u.Path != "" {
		r.fail("GOISH_URL must be an address without a path")
	} else if u.Scheme != "https" && !c.Dev {
		r.fail("GOISH_URL must use https, set GOISH_DEV=1 for local work")
	}
	if c.DatabaseURL == "" {
		r.fail("GOISH_DATABASE_URL is empty")
	}
	if len(c.SecretKey) < 32 && !c.Dev {
		r.fail("GOISH_SECRET_KEY needs at least 32 characters")
	}
	if c.OIDC.ID != "" && !strings.HasPrefix(c.OIDC.Issuer, "https://") && !c.Dev {
		r.fail("GOISH_OIDC_ISSUER must use https")
	}
	if (c.PushPublic == "") != (c.PushPrivate == "") {
		r.fail("GOISH_PUSH_PUBLIC and GOISH_PUSH_PRIVATE go together, run goish push-keys")
	}
	if c.Analyst != "" && len(c.Shared) < 32 {
		r.fail("GOISH_ANALYST_SECRET needs at least 32 characters")
	}
	if c.Mail.SMTPHost != "" && (c.Mail.From == "" || c.Mail.Domain == "") {
		r.fail("GOISH_MAIL_FROM and GOISH_MAIL_DOMAIN are needed for mail")
	}
}
