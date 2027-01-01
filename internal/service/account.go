package service

import (
	"context"
	"errors"
	"net/mail"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

// Identity is what a sign-in provider proved about a person.
type Identity struct {
	Provider      string
	Subject       string
	Login         string
	Name          string
	Email         string
	EmailVerified bool
	Avatar        string
	Lang          string
}

func cleanLogin(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return '-'
	}, s)
	s = strings.ReplaceAll(strings.ReplaceAll(strings.Trim(s, "-_."), "_", "-"), ".", "-")
	if s == "" {
		return "user"
	}
	return s[:min(len(s), 39)]
}

// SignIn finds or creates the account of an identity; email never joins accounts.
func (s *Service) SignIn(ctx context.Context, id Identity) (db.User, error) {
	var u db.User
	err := s.tx(ctx, &Actor{Source: domain.SourceSystem}, func(tx *Tx) error {
		if err := tx.serialize(ctx, uuid.NewSHA1(uuid.NameSpaceOID, []byte(id.Provider+"\n"+id.Subject)), "identity"); err != nil {
			return err
		}
		var err error
		if u, err = tx.GetUserByIdentity(ctx, id.Provider, id.Subject); err == nil {
			if u.BlockedAt != nil {
				return domain.ErrForbidden.WithMessage("This account is blocked")
			}
			if err := tx.TouchIdentity(ctx, id.Provider, id.Subject, id.Login); err != nil {
				return err
			}
			if id.Avatar != "" && id.Avatar != u.AvatarUrl {
				return tx.SetAvatar(ctx, u.ID, id.Avatar)
			}
			return nil
		}
		login := cleanLogin(id.Login)
		base := login
		for n := 2; ; n++ {
			if _, err := tx.GetUserByLogin(ctx, login); err != nil {
				break
			}
			login = base[:min(len(base), 35)] + "-" + string(rune('0'+n%10))
			if n > 9 {
				login = base[:min(len(base), 30)] + "-" + uuid.NewString()[:6]
			}
		}
		name := strings.TrimSpace(id.Name)
		if name == "" || utf8.RuneCountInString(name) > 100 {
			name = login
		}
		var email *string
		if a, err := mail.ParseAddress(id.Email); err == nil && id.EmailVerified {
			email = &a.Address
		}
		if u, err = tx.CreateUser(ctx, login, name, email, email != nil, id.Lang); err != nil {
			return err
		}
		if id.Avatar != "" {
			if err := tx.SetAvatar(ctx, u.ID, id.Avatar); err != nil {
				return err
			}
			u.AvatarUrl = id.Avatar
		}
		return tx.CreateIdentity(ctx, id.Provider, id.Subject, u.ID, id.Login)
	})
	return u, err
}

func (s *Service) LinkIdentity(ctx context.Context, a *Actor, id Identity) error {
	if err := a.interactive(true); err != nil {
		return err
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		if owner, err := tx.GetUserByIdentity(ctx, id.Provider, id.Subject); err == nil {
			if owner.ID == a.User.ID {
				return nil
			}
			return domain.Conflict("identity_taken", "This sign-in already belongs to another account")
		}
		if err := tx.CreateIdentity(ctx, id.Provider, id.Subject, a.User.ID, id.Login); err != nil {
			return err
		}
		return tx.audit(ctx, "identity.link", id.Provider, nil, nil)
	})
}

func (s *Service) UnlinkIdentity(ctx context.Context, a *Actor, provider string, enabled []string) error {
	if err := a.interactive(true); err != nil {
		return err
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		all, err := tx.ListIdentities(ctx, a.User.ID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(all, func(i db.Identity) bool { return i.Provider != provider && slices.Contains(enabled, i.Provider) }) {
			return domain.Conflict("last_identity", "This is your last way to sign in")
		}
		n, err := tx.DeleteIdentity(ctx, a.User.ID, provider)
		if err != nil || n == 0 {
			return cmpErr(err, domain.ErrNotFound)
		}
		return tx.audit(ctx, "identity.unlink", provider, nil, nil)
	})
}

func (s *Service) StartSession(ctx context.Context, u db.User, agent string) (string, db.Session, error) {
	secret, hash := Secret("")
	csrf, _ := Secret("")
	ses, err := s.q.CreateSession(ctx, hash, csrf, u.ID, domain.Shorten(agent, 200))
	return secret, ses, translate(err)
}

func (s *Service) Session(ctx context.Context, secret string) (db.GetSessionRow, error) {
	row, err := s.q.GetSession(ctx, Hash(secret))
	if err != nil {
		return row, translate(err)
	}
	return row, translate(s.q.TouchSession(ctx, row.Session.ID))
}

func (s *Service) Sessions(ctx context.Context, a *Actor) ([]db.Session, error) {
	if err := a.interactive(false); err != nil {
		return nil, err
	}
	l, err := s.q.ListSessions(ctx, a.User.ID)
	return l, translate(err)
}

func (s *Service) EndSession(ctx context.Context, a *Actor, id uuid.UUID) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	n, err := s.q.RevokeSession(ctx, id, a.User.ID)
	if n == 0 {
		return cmpErr(translate(err), domain.ErrNotFound)
	}
	return nil
}

func (s *Service) EndOtherSessions(ctx context.Context, a *Actor, keep uuid.UUID, tokens bool) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		if err := tx.RevokeSessions(ctx, a.User.ID, keep); err != nil {
			return err
		}
		if tokens {
			if err := tx.RevokeUserTokens(ctx, a.User.ID); err != nil {
				return err
			}
			if err := tx.RevokeUserGrants(ctx, a.User.ID); err != nil {
				return err
			}
		}
		return tx.audit(ctx, "session.end_all", "", nil, map[string]any{"tokens": tokens})
	})
}

type ProfileInput struct {
	Name      *string   `json:"name,omitempty"`
	TimeZone  *string   `json:"time_zone,omitempty"`
	Lang      *string   `json:"lang,omitempty"`
	Theme     *string   `json:"theme,omitempty"`
	Shortcuts *bool     `json:"shortcuts,omitempty"`
	Muted     *[]string `json:"muted_kinds,omitempty"`
	Mail      *[]string `json:"mail_kinds,omitempty"`
	Push      *[]string `json:"push_kinds,omitempty"`
	Digest    *bool     `json:"digest,omitempty"`
}

// NoticeKinds are the notification types a person can turn on and off.
var NoticeKinds = []string{"assigned", "mention", "comment", "status", "question", "reply", "report", "decision", "due", "reminder", "unblocked", "agent"}

func (s *Service) UpdateProfile(ctx context.Context, a *Actor, in ProfileInput) (db.User, error) {
	if err := a.personal(ScopeAccount); err != nil {
		return db.User{}, err
	}
	u := *a.User
	if in.Name != nil {
		if u.Name = strings.TrimSpace(*in.Name); u.Name == "" || utf8.RuneCountInString(u.Name) > 100 {
			return u, domain.Invalid("name", "Enter a name up to 100 characters")
		}
	}
	if in.TimeZone != nil {
		if _, err := time.LoadLocation(*in.TimeZone); err != nil || *in.TimeZone == "" {
			return u, domain.Invalid("time_zone", "Unknown time zone")
		}
		u.Tz = *in.TimeZone
	}
	if in.Lang != nil {
		if !domain.In([]string{"", "en", "ru"}, *in.Lang) {
			return u, domain.Invalid("lang", "Choose a language from the list")
		}
		u.Lang = *in.Lang
	}
	if in.Theme != nil {
		if !domain.In([]string{"system", "light", "dark"}, *in.Theme) {
			return u, domain.Invalid("theme", "Choose a theme from the list")
		}
		u.Theme = *in.Theme
	}
	set(&u.Shortcuts, in.Shortcuts)
	set(&u.Digest, in.Digest)
	for _, l := range []struct {
		in  *[]string
		out *[]string
	}{{in.Muted, &u.MutedKinds}, {in.Mail, &u.MailKinds}, {in.Push, &u.PushKinds}} {
		if l.in != nil {
			*l.out = []string{}
			for _, k := range *l.in {
				if domain.In(NoticeKinds, k) && !slices.Contains(*l.out, k) {
					*l.out = append(*l.out, k)
				}
			}
		}
	}
	u, err := s.q.UpdateProfile(ctx, db.UpdateProfileParams{ID: u.ID, Name: u.Name, Tz: u.Tz, Lang: u.Lang, Theme: u.Theme, Shortcuts: u.Shortcuts, MutedKinds: u.MutedKinds, MailKinds: u.MailKinds, PushKinds: u.PushKinds, Digest: u.Digest})
	return u, translate(err)
}

type TokenInput struct {
	Name          string              `json:"name"`
	Description   string              `json:"description,omitempty"`
	Kind          string              `json:"kind"`
	Scopes        []string            `json:"scopes"`
	AllProjects   bool                `json:"all_projects,omitempty"`
	Projects      []string            `json:"projects,omitempty"`
	ProjectScopes map[string][]string `json:"project_scopes,omitempty"`
	Networks      []string            `json:"networks,omitempty"`
	Days          int                 `json:"days,omitempty"`
}

type TokenView struct {
	ID            uuid.UUID           `json:"id"`
	Name          string              `json:"name"`
	Description   string              `json:"description"`
	Kind          string              `json:"kind"`
	Scopes        []string            `json:"scopes"`
	AllProjects   bool                `json:"all_projects"`
	Projects      []string            `json:"projects"`
	ProjectScopes map[string][]string `json:"project_scopes,omitempty"`
	Networks      []string            `json:"networks,omitempty"`
	ExpiresAt     time.Time           `json:"expires_at"`
	LastUsedAt    *time.Time          `json:"last_used_at"`
	Secret        string              `json:"secret,omitempty"`
}

func validScopes(in []string) ([]string, error) {
	out := []string{}
	for _, v := range in {
		if !domain.In(AllScopes, v) {
			return nil, domain.Invalid("scopes", "Unknown permission %s", v)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

type tokenRow struct {
	scopes   []string
	projects []uuid.UUID
	own      map[uuid.UUID][]string
	networks []string
}

func (s *Service) checkToken(ctx context.Context, a *Actor, in *TokenInput) (tokenRow, error) {
	var out tokenRow
	var err error
	if in.Name = strings.TrimSpace(in.Name); in.Name == "" || utf8.RuneCountInString(in.Name) > 100 || len(in.Description) > 1000 {
		return out, domain.Invalid("name", "Enter a name up to 100 characters")
	}
	if out.scopes, err = validScopes(in.Scopes); err != nil {
		return out, err
	}
	out.projects, out.own, out.networks = []uuid.UUID{}, map[uuid.UUID][]string{}, []string{}
	if in.AllProjects {
		in.Projects = nil
	}
	for _, key := range in.Projects {
		x, err := s.Project(ctx, a, strings.ToUpper(key))
		if err != nil {
			return out, domain.Invalid("projects", "Choose projects you can open")
		}
		out.projects = append(out.projects, x.Project.ID)
		if own, ok := in.ProjectScopes[key]; ok {
			if out.own[x.Project.ID], err = validScopes(own); err != nil {
				return out, err
			}
		}
	}
	if len(out.scopes) == 0 && len(out.own) == 0 {
		return out, domain.Invalid("scopes", "Choose at least one permission")
	}
	for _, n := range in.Networks {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		p, err := netip.ParsePrefix(n)
		if err != nil {
			addr, err := netip.ParseAddr(n)
			if err != nil {
				return out, domain.Invalid("networks", "Use addresses like 203.0.113.0/24")
			}
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		out.networks = append(out.networks, p.Masked().String())
	}
	return out, nil
}

func (s *Service) CreateToken(ctx context.Context, a *Actor, in TokenInput) (TokenView, error) {
	if err := a.interactive(true); err != nil {
		return TokenView{}, err
	}
	if in.Kind != "api" && in.Kind != "mcp" {
		return TokenView{}, domain.Invalid("kind", "Choose REST API or MCP")
	}
	if in.Days == 0 {
		in.Days = 30
	}
	if in.Days < 1 || in.Days > 90 {
		return TokenView{}, domain.Invalid("days", "A token lives from 1 to 90 days")
	}
	row, err := s.checkToken(ctx, a, &in)
	if err != nil {
		return TokenView{}, err
	}
	secret, hash := Secret("goish_" + in.Kind + "_")
	var t db.ApiToken
	err = s.tx(ctx, a, func(tx *Tx) error {
		if t, err = tx.Queries.CreateToken(ctx, db.CreateTokenParams{UserID: a.User.ID, Name: in.Name, Kind: in.Kind, Description: in.Description, Scopes: row.scopes, AllProjects: in.AllProjects, Projects: row.projects,
			ProjectScopes: raw(row.own), Networks: row.networks, SecretHash: hash, ExpiresAt: s.now().Add(time.Duration(in.Days) * 24 * time.Hour)}); err != nil {
			return err
		}
		return tx.audit(ctx, "token.create", in.Name, nil, map[string]any{"kind": in.Kind, "scopes": row.scopes})
	})
	v := s.tokenView(ctx, t)
	v.Secret = secret
	return v, err
}

func (s *Service) UpdateToken(ctx context.Context, a *Actor, id uuid.UUID, in TokenInput) (TokenView, error) {
	if err := a.interactive(true); err != nil {
		return TokenView{}, err
	}
	row, err := s.checkToken(ctx, a, &in)
	if err != nil {
		return TokenView{}, err
	}
	var t db.ApiToken
	err = s.tx(ctx, a, func(tx *Tx) error {
		if t, err = tx.Queries.UpdateToken(ctx, db.UpdateTokenParams{ID: id, UserID: a.User.ID, Name: in.Name, Description: in.Description, Scopes: row.scopes, AllProjects: in.AllProjects, Projects: row.projects, ProjectScopes: raw(row.own), Networks: row.networks}); err != nil {
			return err
		}
		return tx.audit(ctx, "token.update", in.Name, nil, map[string]any{"scopes": row.scopes})
	})
	return s.tokenView(ctx, t), err
}

func (s *Service) RotateToken(ctx context.Context, a *Actor, id uuid.UUID) (TokenView, error) {
	if err := a.interactive(true); err != nil {
		return TokenView{}, err
	}
	var t db.ApiToken
	var secret string
	err := s.tx(ctx, a, func(tx *Tx) error {
		all, err := tx.ListTokens(ctx, a.User.ID)
		if err != nil {
			return err
		}
		n := slices.IndexFunc(all, func(t db.ApiToken) bool { return t.ID == id })
		if n < 0 {
			return domain.ErrNotFound
		}
		var hash []byte
		secret, hash = Secret("goish_" + all[n].Kind + "_")
		life := min(all[n].ExpiresAt.Sub(all[n].CreatedAt), 90*24*time.Hour)
		if t, err = tx.Queries.RotateToken(ctx, id, a.User.ID, hash, s.now().Add(life)); err != nil {
			return err
		}
		return tx.audit(ctx, "token.rotate", t.Name, nil, nil)
	})
	v := s.tokenView(ctx, t)
	v.Secret = secret
	return v, err
}

func (s *Service) tokenView(ctx context.Context, t db.ApiToken) TokenView {
	v := TokenView{ID: t.ID, Name: t.Name, Description: t.Description, Kind: t.Kind, Scopes: t.Scopes, AllProjects: t.AllProjects, Projects: []string{}, Networks: t.Networks, ExpiresAt: t.ExpiresAt, LastUsedAt: t.LastUsedAt}
	own := decode[map[uuid.UUID][]string](t.ProjectScopes)
	for _, id := range t.Projects {
		if p, err := s.q.GetProject(ctx, id); err == nil {
			v.Projects = append(v.Projects, p.Key)
			if o, ok := own[id]; ok {
				if v.ProjectScopes == nil {
					v.ProjectScopes = map[string][]string{}
				}
				v.ProjectScopes[p.Key] = o
			}
		}
	}
	return v
}

func (s *Service) Tokens(ctx context.Context, a *Actor) ([]TokenView, error) {
	if err := a.interactive(false); err != nil {
		return nil, err
	}
	rows, err := s.q.ListTokens(ctx, a.User.ID)
	out := make([]TokenView, 0, len(rows))
	for _, t := range rows {
		out = append(out, s.tokenView(ctx, t))
	}
	return out, translate(err)
}

func (s *Service) RevokeToken(ctx context.Context, a *Actor, id uuid.UUID) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		n, err := tx.Queries.RevokeToken(ctx, id, a.User.ID)
		if err != nil || n == 0 {
			return cmpErr(err, domain.ErrNotFound)
		}
		return tx.audit(ctx, "token.revoke", id.String(), nil, nil)
	})
}

// TokenActor authenticates a bearer token of the given kind from an address.
func (s *Service) TokenActor(ctx context.Context, secret, kind, ip string) (*Actor, error) {
	row, err := s.q.GetTokenBySecret(ctx, Hash(secret))
	if err != nil {
		if e := translate(err); !errors.Is(e, domain.ErrNotFound) {
			return nil, e
		}
		return nil, domain.ErrUnauthorized
	}
	t := row.ApiToken
	if t.Kind != kind {
		return nil, domain.ErrUnauthorized
	}
	a, err := tokenIdentity(t, row.User, ip)
	if err != nil {
		return nil, err
	}
	if err := s.q.TouchToken(ctx, t.ID); err != nil {
		return nil, translate(err)
	}
	return a, nil
}
func tokenIdentity(t db.ApiToken, u db.User, ip string) (*Actor, error) {
	g := &Grant{ID: t.ID.String(), All: t.AllProjects, Projects: t.Projects, Scopes: t.Scopes, ProjectScopes: decode[map[uuid.UUID][]string](t.ProjectScopes)}
	for _, n := range t.Networks {
		if p, err := netip.ParsePrefix(n); err == nil {
			g.Networks = append(g.Networks, p)
		}
	}
	if len(g.Networks) > 0 {
		addr, err := netip.ParseAddr(ip)
		if err != nil || !slices.ContainsFunc(g.Networks, func(p netip.Prefix) bool { return p.Contains(addr.Unmap()) }) {
			return nil, domain.ErrForbidden.WithMessage("This token does not work from your address")
		}
	}
	return &Actor{User: &u, Source: t.Kind, Client: t.Name, Grant: g, IP: ip}, nil
}

func (s *Service) Grants(ctx context.Context, a *Actor) ([]db.ListGrantsRow, error) {
	if err := a.interactive(false); err != nil {
		return nil, err
	}
	g, err := s.q.ListGrants(ctx, a.User.ID)
	return g, translate(err)
}

func (s *Service) RevokeGrant(ctx context.Context, a *Actor, id string) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		n, err := tx.Queries.RevokeGrant(ctx, id, a.User.ID)
		if err != nil || n == 0 {
			return cmpErr(err, domain.ErrNotFound)
		}
		return tx.audit(ctx, "grant.revoke", id, nil, nil)
	})
}

type UserFlags struct {
	Admin   *bool `json:"is_admin,omitempty"`
	Create  *bool `json:"can_create_projects,omitempty"`
	Chat    *bool `json:"can_chat,omitempty"`
	Blocked *bool `json:"blocked,omitempty"`
}

func (s *Service) Users(ctx context.Context, a *Actor, search string) ([]db.User, error) {
	if err := a.admin(false); err != nil {
		return nil, err
	}
	u, err := s.q.ListUsers(ctx, search)
	return u, translate(err)
}

func (s *Service) SetFlags(ctx context.Context, a *Actor, id uuid.UUID, in UserFlags) (db.User, error) {
	if err := a.admin(true); err != nil {
		return db.User{}, err
	}
	var u db.User
	err := s.tx(ctx, a, func(tx *Tx) (err error) {
		if u, err = tx.GetUser(ctx, id); err != nil {
			return err
		}
		set(&u.IsAdmin, in.Admin)
		set(&u.CanCreate, in.Create)
		set(&u.CanChat, in.Chat)
		if in.Blocked != nil {
			u.BlockedAt = nil
			if *in.Blocked {
				u.BlockedAt = ptr(s.now())
				if err := tx.RevokeSessions(ctx, id, uuid.Nil); err != nil {
					return err
				}
				if err := tx.RevokeUserTokens(ctx, id); err != nil {
					return err
				}
				if err := tx.RevokeUserGrants(ctx, id); err != nil {
					return err
				}
			}
		}
		return tx.applyFlags(ctx, &u)
	})
	return u, err
}

func (tx *Tx) applyFlags(ctx context.Context, u *db.User) (err error) {
	if *u, err = tx.SetUserFlags(ctx, u.ID, u.IsAdmin, u.CanCreate, u.CanChat, u.BlockedAt); err != nil {
		return err
	}
	n, err := tx.CountAdmins(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.Conflict("last_admin", "The instance needs at least one administrator")
	}
	return tx.audit(ctx, "user.flags", u.Login, nil, map[string]any{"admin": u.IsAdmin, "create": u.CanCreate, "chat": u.CanChat, "blocked": u.BlockedAt != nil})
}

// GrantAdmin works only from the server command line, by provider and numeric ID.
func (s *Service) GrantAdmin(ctx context.Context, provider, subject, login string) (db.User, error) {
	var u db.User
	err := s.tx(ctx, System(), func(tx *Tx) (err error) {
		if u, err = tx.GetUserByIdentity(ctx, provider, subject); err != nil {
			if login == "" {
				return domain.ErrNotFound.WithMessage("Sign in once with this account or give a login")
			}
			if u, err = tx.CreateUser(ctx, cleanLogin(login), login, nil, false, ""); err != nil {
				return err
			}
			if err = tx.CreateIdentity(ctx, provider, subject, u.ID, login); err != nil {
				return err
			}
		}
		u.IsAdmin, u.CanCreate, u.CanChat = true, true, true
		return tx.applyFlags(ctx, &u)
	})
	return u, err
}

type PushInput struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

func (s *Service) AddPush(ctx context.Context, a *Actor, in PushInput, agent string) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	if !strings.HasPrefix(in.Endpoint, "https://") || len(in.Endpoint) > 2000 || len(in.Keys.P256dh) > 200 || len(in.Keys.Auth) > 100 || in.Keys.P256dh == "" || in.Keys.Auth == "" {
		return domain.ErrInvalid
	}
	return translate(s.q.AddPush(ctx, in.Endpoint, a.User.ID, in.Keys.P256dh, in.Keys.Auth, domain.Shorten(agent, 200)))
}

func (s *Service) RemovePush(ctx context.Context, a *Actor, endpoint string) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	return translate(s.q.DeleteOwnPush(ctx, endpoint, a.User.ID))
}

// EndAccess closes everything that lets somebody in; people sign in again after a restore.
func (s *Service) EndAccess(ctx context.Context) error {
	return s.tx(ctx, System(), func(tx *Tx) error {
		for _, sql := range []string{
			`update sessions set revoked_at = now() where revoked_at is null`, `update api_tokens set revoked_at = now() where revoked_at is null`, `update oauth_grants set revoked_at = now() where revoked_at is null`,
			`delete from oauth_sessions`, `delete from mail_confirmations`, `update invitations set revoked_at = now() where used_at is null and revoked_at is null`, `delete from confirmations where used_at is null`,
		} {
			if _, err := tx.Exec(ctx, sql); err != nil {
				return err
			}
		}
		return tx.audit(ctx, "access.end_all", "", nil, nil)
	})
}
