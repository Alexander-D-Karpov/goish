package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

const (
	codeLife   = time.Minute
	accessLife = time.Hour
)

// OAuthError uses the closed list of codes from RFC 6749.
type OAuthError struct{ Code, Text string }

func (e *OAuthError) Error() string { return e.Code + ": " + e.Text }

func oauth(code, text string) error { return &OAuthError{code, text} }

// OAuthClient is added by an administrator, applications cannot register themselves.
type OAuthClient struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Redirects []string `json:"redirect_uris"`
}

func (s *Service) OAuthClients(ctx context.Context, a *Actor) ([]OAuthClient, error) {
	if err := a.admin(false); err != nil {
		return nil, err
	}
	return many[OAuthClient](ctx, s.pool, `select id, name, redirect_uris as redirects from oauth_clients order by name`)
}

func (s *Service) AddOAuthClient(ctx context.Context, a *Actor, name string, redirects []string) (OAuthClient, error) {
	if err := a.admin(true); err != nil {
		return OAuthClient{}, err
	}
	c := OAuthClient{ID: "goish-" + strings.ToLower(uuid.NewString()[:13]), Name: strings.TrimSpace(name), Redirects: cleanList(redirects, 10, 500)}
	if c.Name == "" || len([]rune(c.Name)) > 100 {
		return c, domain.Invalid("name", "Enter a name up to 100 characters")
	}
	if len(c.Redirects) == 0 {
		return c, domain.Invalid("redirect_uris", "Add at least one return address")
	}
	for _, r := range c.Redirects {
		u, err := url.Parse(r)
		if err != nil || u.Host == "" || u.Fragment != "" || u.User != nil || (u.Scheme != "https" && !loopback(u)) {
			return c, domain.Invalid("redirect_uris", "Return addresses use https or http://127.0.0.1")
		}
	}
	return c, s.tx(ctx, a, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `insert into oauth_clients (id, name, redirect_uris) values ($1, $2, $3)`, c.ID, c.Name, c.Redirects); err != nil {
			return err
		}
		return tx.audit(ctx, "oauth.client_add", c.Name, nil, nil)
	})
}

func (s *Service) RemoveOAuthClient(ctx context.Context, a *Actor, id string) error {
	if err := a.admin(true); err != nil {
		return err
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `delete from oauth_sessions where request_id in (select id from oauth_grants where client_id = $1)`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `delete from oauth_clients where id = $1`, id); err != nil {
			return err
		}
		return tx.audit(ctx, "oauth.client_remove", id, nil, nil)
	})
}

func loopback(u *url.URL) bool {
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()))
}

// redirectAllowed compares exactly; only the port of a local program may differ.
func redirectAllowed(list []string, sent string) bool {
	if slices.Contains(list, sent) {
		return true
	}
	u, err := url.Parse(sent)
	if err != nil || !loopback(u) || u.User != nil || u.Fragment != "" {
		return false
	}
	return slices.ContainsFunc(list, func(r string) bool {
		k, err := url.Parse(r)
		return err == nil && loopback(k) && k.Hostname() == u.Hostname() && k.Path == u.Path && k.RawQuery == u.RawQuery
	})
}

type Authorize struct {
	Client    OAuthClient
	Redirect  string
	State     string
	Challenge string
	Scopes    []string
}

// CheckAuthorize refuses before a redirect when the client or its address is not known.
func (s *Service) CheckAuthorize(ctx context.Context, q url.Values) (Authorize, bool, error) {
	var in Authorize
	c, err := one[OAuthClient](ctx, s.pool, `select id, name, redirect_uris as redirects from oauth_clients where id = $1`, q.Get("client_id"))
	if err != nil || !redirectAllowed(c.Redirects, q.Get("redirect_uri")) {
		return in, false, oauth("invalid_request", "Unknown application or return address")
	}
	in = Authorize{Client: c, Redirect: q.Get("redirect_uri"), State: q.Get("state"), Challenge: q.Get("code_challenge")}
	if q.Get("response_type") != "code" {
		return in, true, oauth("unsupported_response_type", "Only code is supported")
	}
	if q.Get("code_challenge_method") != "S256" || len(in.Challenge) != 43 {
		return in, true, oauth("invalid_request", "PKCE with S256 is required")
	}
	if r := q["resource"]; len(r) > 0 && (len(r) != 1 || r[0] != s.Resource()) {
		return in, true, oauth("invalid_target", "Unknown resource")
	}
	for _, sc := range strings.Fields(q.Get("scope")) {
		if sc == "offline_access" {
			continue
		}
		if !domain.In(AllScopes, sc) {
			return in, true, oauth("invalid_scope", "Unknown permission")
		}
		in.Scopes = append(in.Scopes, sc)
	}
	if len(in.Scopes) == 0 {
		in.Scopes = []string{ScopeProjectsRead, ScopeIssuesRead}
	}
	return in, true, nil
}

func (s *Service) Resource() string { return s.opt.BaseURL + "/mcp" }

type session struct {
	Client    string `json:"client"`
	Redirect  string `json:"redirect,omitempty"`
	Challenge string `json:"challenge,omitempty"`
}

func signature(secret string) string { return hex.EncodeToString(Hash(secret)) }

func (tx *Tx) issue(ctx context.Context, kind, prefix, grant string, until time.Time, data session) (string, error) {
	secret, _ := Secret(prefix)
	_, err := tx.Exec(ctx, `insert into oauth_sessions (kind, signature, request_id, data, expires_at) values ($1, $2, $3, $4, $5)`, kind, signature(secret), grant, raw(data), until)
	return secret, err
}

type Consent struct {
	Projects []string
	Scopes   []string
	Days     int
}

// Approve stores the choice of the person and returns a one-minute code.
func (s *Service) Approve(ctx context.Context, a *Actor, in Authorize, c Consent) (string, error) {
	if err := a.interactive(false); err != nil {
		return "", err
	}
	scopes, err := validScopes(c.Scopes)
	if err != nil {
		return "", err
	}
	scopes = slices.DeleteFunc(scopes, func(v string) bool { return !slices.Contains(in.Scopes, v) })
	if len(scopes) == 0 {
		return "", domain.Invalid("scopes", "Choose at least one permission")
	}
	if c.Days < 1 || c.Days > 90 {
		c.Days = 30
	}
	projects := []uuid.UUID{}
	for _, key := range c.Projects {
		x, err := s.Project(ctx, a, strings.ToUpper(key))
		if err != nil {
			return "", domain.Invalid("projects", "Choose projects you can open")
		}
		projects = append(projects, x.Project.ID)
	}
	code, grant := "", uuid.NewString()
	err = s.tx(ctx, a, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `insert into oauth_grants (id, user_id, client_id, scopes, projects, expires_at) values ($1, $2, $3, $4, $5, $6)`, grant, a.User.ID, in.Client.ID, scopes, projects, s.now().Add(time.Duration(c.Days)*24*time.Hour)); err != nil {
			return err
		}
		if code, err = tx.issue(ctx, "code", "goish_code_", grant, s.now().Add(codeLife), session{in.Client.ID, in.Redirect, in.Challenge}); err != nil {
			return err
		}
		return tx.audit(ctx, "oauth.approve", in.Client.Name, nil, map[string]any{"scopes": scopes, "projects": c.Projects})
	})
	return code, err
}

type TokenAnswer struct {
	Access  string `json:"access_token"`
	Type    string `json:"token_type"`
	Expires int    `json:"expires_in"`
	Refresh string `json:"refresh_token"`
	Scope   string `json:"scope"`
}

type stored struct {
	RequestID string
	Data      json.RawMessage
	Active    bool
	ExpiresAt time.Time
}

// Exchange spends a code or a refresh token once; a second use closes the whole grant.
func (s *Service) Exchange(ctx context.Context, form url.Values) (TokenAnswer, error) {
	var out TokenAnswer
	if r := form["resource"]; len(r) > 0 && (len(r) != 1 || r[0] != s.Resource()) {
		return out, oauth("invalid_target", "Unknown resource")
	}
	kind, secret := "code", form.Get("code")
	switch form.Get("grant_type") {
	case "authorization_code":
	case "refresh_token":
		kind, secret = "refresh", form.Get("refresh_token")
	default:
		return out, oauth("unsupported_grant_type", "Use authorization_code or refresh_token")
	}
	bad := oauth("invalid_grant", "The code or token is not valid")
	reused := ""
	err := s.tx(ctx, &Actor{Source: domain.SourceSystem}, func(tx *Tx) error {
		reused = ""
		rows, _ := tx.Query(ctx, `select request_id, data, active, expires_at from oauth_sessions where kind = $1 and signature = $2 for update`, kind, signature(secret))
		row, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[stored])
		if err != nil {
			return bad
		}
		ses := decode[session](row.Data)
		if !row.Active {
			reused = row.RequestID
			return bad
		}
		if row.ExpiresAt.Before(s.now()) || form.Get("client_id") != ses.Client {
			return bad
		}
		if kind == "code" && (form.Get("redirect_uri") != ses.Redirect || !verifies(form.Get("code_verifier"), ses.Challenge)) {
			return bad
		}
		var g db.OauthGrant
		grants, _ := tx.Query(ctx, `select g.* from oauth_grants g join users u on u.id = g.user_id where g.id = $1 and g.revoked_at is null and g.expires_at > now() and u.blocked_at is null for update of g`, row.RequestID)
		if g, err = pgx.CollectExactlyOneRow(grants, pgx.RowToStructByName[db.OauthGrant]); err != nil {
			return bad
		}
		if _, err := tx.Exec(ctx, `update oauth_sessions set active = false where kind = $1 and signature = $2`, kind, signature(secret)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `delete from oauth_sessions where kind = 'access' and request_id = $1`, g.ID); err != nil {
			return err
		}
		until := s.now().Add(accessLife)
		if g.ExpiresAt.Before(until) {
			until = g.ExpiresAt
		}
		if out.Access, err = tx.issue(ctx, "access", "goish_mcp_", g.ID, until, session{Client: g.ClientID}); err != nil {
			return err
		}
		out.Refresh, err = tx.issue(ctx, "refresh", "goish_refresh_", g.ID, g.ExpiresAt, session{Client: g.ClientID})
		out.Type, out.Expires, out.Scope = "Bearer", int(until.Sub(s.now()).Seconds()), strings.Join(g.Scopes, " ")
		return err
	})
	if reused != "" {
		if _, err := s.pool.Exec(ctx, `update oauth_grants set revoked_at = now() where id = $1 and revoked_at is null`, reused); err != nil {
			return TokenAnswer{}, translate(err)
		}
		s.log.WarnContext(ctx, "a spent oauth secret was used again, the grant is revoked", "grant", reused)
	}
	if err != nil {
		return TokenAnswer{}, err
	}
	return out, nil
}

func verifies(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

// Forget implements RFC 7009: any secret of a grant closes the grant.
func (s *Service) Forget(ctx context.Context, secret string) error {
	_, err := s.pool.Exec(ctx, `update oauth_grants set revoked_at = now() where revoked_at is null and id in (select request_id from oauth_sessions where signature = $1)`, signature(secret))
	return translate(err)
}

// AgentActor accepts tokens made by hand and tokens issued over OAuth.
func (s *Service) AgentActor(ctx context.Context, secret, ip string) (*Actor, error) {
	a, err := s.TokenActor(ctx, secret, "mcp", ip)
	if err == nil || domain.AsError(err) != domain.ErrUnauthorized {
		return a, err
	}
	rows, _ := s.pool.Query(ctx, `select g.*, c.name as client_name from oauth_sessions s join oauth_grants g on g.id = s.request_id join oauth_clients c on c.id = g.client_id
		where s.kind = 'access' and s.signature = $1 and s.active and s.expires_at > now() and g.revoked_at is null and g.expires_at > now()`, signature(secret))
	g, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[struct {
		db.OauthGrant
		ClientName string
	}])
	if err != nil {
		if e := translate(err); !errors.Is(e, domain.ErrNotFound) {
			return nil, e
		}
		return nil, domain.ErrUnauthorized
	}
	u, err := s.q.GetUser(ctx, g.UserID)
	if err != nil || u.BlockedAt != nil {
		return nil, domain.ErrUnauthorized
	}
	if _, err := s.pool.Exec(ctx, `update oauth_grants set last_used_at = now() where id = $1 and (last_used_at is null or last_used_at < now() - interval '1 minute')`, g.ID); err != nil {
		return nil, translate(err)
	}
	return &Actor{User: &u, Source: domain.SourceMCP, Client: g.ClientName, IP: ip, Grant: &Grant{sessionDigest: Hash(signature(secret)), ID: g.ID, Projects: g.Projects, Scopes: g.Scopes}}, nil
}
