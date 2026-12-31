package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

// Provider is one button on the sign-in page.
type Provider struct {
	ID       string
	Name     string
	ClientID string
	Secret   string
	Issuer   string
	GitHub   string
}

type login struct {
	Provider
	conf  oauth2.Config
	mu    sync.Mutex
	oidc  *oidc.Provider
	http  *http.Client
	apiGH string
}

const stateLife = 10 * time.Minute

func newLogin(p Provider, base string) *login {
	l := &login{Provider: p, conf: oauth2.Config{ClientID: p.ClientID, ClientSecret: p.Secret, RedirectURL: base + "/auth/" + p.ID + "/callback"}, http: &http.Client{Timeout: 15 * time.Second}}
	if p.GitHub != "" {
		l.apiGH = "https://api.github.com"
		if p.GitHub != "https://github.com" {
			l.apiGH = p.GitHub
		}
		l.conf.Endpoint = oauth2.Endpoint{AuthURL: p.GitHub + "/login/oauth/authorize", TokenURL: p.GitHub + "/login/oauth/access_token"}
		return l
	}
	l.conf.Scopes = []string{oidc.ScopeOpenID, "profile", "email"}
	return l
}

// discover asks the issuer once; a provider that is down does not break the others.
func (l *login) discover(ctx context.Context) error {
	if l.GitHub != "" {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.oidc != nil {
		return nil
	}
	p, err := oidc.NewProvider(oidc.ClientContext(context.WithoutCancel(ctx), l.http), l.Issuer)
	if err != nil {
		return domain.ErrUnavailable.WithMessage("%s does not answer, use another way to sign in", l.Name)
	}
	l.oidc, l.conf.Endpoint = p, p.Endpoint()
	return nil
}

type attempt struct {
	Provider string `json:"p"`
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Next     string `json:"to"`
	Link     string `json:"l,omitempty"`
	Until    int64  `json:"u"`
}

const attemptCookie = "goish-login"

func (s *Web) seal(v any) string {
	b, _ := json.Marshal(v)
	body := base64.RawURLEncoding.EncodeToString(b)
	return body + "." + s.sign(body)
}

func (s *Web) sign(body string) string {
	m := hmac.New(sha256.New, s.opt.SecretKey)
	m.Write([]byte("login\x00" + body))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Web) unseal(sealed string, v any) bool {
	body, mac, ok := strings.Cut(sealed, ".")
	if !ok || !hmac.Equal([]byte(mac), []byte(s.sign(body))) {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(body)
	return err == nil && json.Unmarshal(b, v) == nil
}

func (s *Web) attemptName() string {
	if s.auth.Secure() {
		return "__Host-" + attemptCookie
	}
	return attemptCookie
}

func (p *page) startLogin() error {
	l := p.web.logins[p.PathValue("provider")]
	if l == nil {
		return domain.ErrNotFound
	}
	if err := l.discover(p.ctx()); err != nil {
		return err
	}
	state, _ := service.Secret("")
	random, _ := service.Secret("")
	a := attempt{Provider: l.ID, State: state, Nonce: random, Verifier: oauth2.GenerateVerifier(), Next: local(p.query("next")), Until: p.web.now().Add(stateLife).Unix()}
	if p.query("link") == "1" && p.actor.User != nil {
		a.Link = p.actor.User.ID.String()
	}
	http.SetCookie(p.w, &http.Cookie{Name: p.web.attemptName(), Value: p.web.seal(a), Path: "/", MaxAge: int(stateLife.Seconds()), HttpOnly: true, Secure: p.web.auth.Secure(), SameSite: http.SameSiteLaxMode})
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(a.Verifier)}
	if l.GitHub == "" {
		opts = append(opts, oidc.Nonce(a.Nonce))
	}
	if p.query("fresh") == "1" && l.GitHub == "" {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"))
	}
	return p.redirect(l.conf.AuthCodeURL(a.State, opts...))
}

func (p *page) finishLogin() error {
	var a attempt
	c, err := p.Cookie(p.web.attemptName())
	http.SetCookie(p.w, &http.Cookie{Name: p.web.attemptName(), Path: "/", MaxAge: -1, HttpOnly: true, Secure: p.web.auth.Secure(), SameSite: http.SameSiteLaxMode})
	expired := &domain.Error{Code: "login_expired", Status: http.StatusBadRequest, Message: "The sign-in took too long or was started in another tab, try again"}
	if err != nil || !p.web.unseal(c.Value, &a) || a.Until < p.web.now().Unix() || a.Provider != p.PathValue("provider") || a.State != p.query("state") {
		return expired
	}
	l := p.web.logins[a.Provider]
	if l == nil {
		return domain.ErrNotFound
	}
	if p.query("error") != "" || p.query("code") == "" {
		return &domain.Error{Code: "login_cancelled", Status: http.StatusBadRequest, Message: "The sign-in was cancelled"}
	}
	id, err := l.identity(p.ctx(), p.query("code"), a)
	if err != nil {
		p.web.log.WarnContext(p.ctx(), "sign-in failed", "provider", l.ID, "error", err)
		return domain.ErrUnavailable.WithMessage("%s did not confirm the sign-in, try again", l.Name)
	}
	if a.Link != "" {
		if p.actor.User == nil || p.actor.User.ID.String() != a.Link {
			return expired
		}
		if err := p.web.svc.LinkIdentity(p.ctx(), p.actor, id); err != nil {
			return err
		}
		return p.redirect(local(a.Next))
	}
	id.Lang = ""
	u, err := p.web.svc.SignIn(p.ctx(), id)
	if err != nil {
		return err
	}
	secret, _, err := p.web.svc.StartSession(p.ctx(), u, agentName(p.UserAgent()))
	if err != nil {
		return err
	}
	p.web.auth.SetCookie(p.w, secret)
	return p.redirect(local(a.Next))
}

func (l *login) identity(ctx context.Context, code string, a attempt) (service.Identity, error) {
	if err := l.discover(ctx); err != nil {
		return service.Identity{}, err
	}
	ctx = oidc.ClientContext(ctx, l.http)
	tok, err := l.conf.Exchange(ctx, code, oauth2.VerifierOption(a.Verifier))
	if err != nil {
		return service.Identity{}, errors.New("the code was not accepted")
	}
	if l.GitHub != "" {
		return l.github(ctx, tok)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok {
		return service.Identity{}, errors.New("no id token")
	}
	t, err := l.oidc.Verifier(&oidc.Config{ClientID: l.ClientID}).Verify(ctx, raw)
	if err != nil {
		return service.Identity{}, err
	}
	if t.Nonce != a.Nonce {
		return service.Identity{}, errors.New("the nonce differs")
	}
	var c struct {
		Login    string `json:"preferred_username"`
		Name     string `json:"name"`
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
		Picture  string `json:"picture"`
	}
	if err := t.Claims(&c); err != nil {
		return service.Identity{}, err
	}
	if info, err := l.oidc.UserInfo(ctx, oauth2.StaticTokenSource(tok)); err == nil && info.Subject == t.Subject {
		_ = info.Claims(&c)
	}
	if c.Login == "" {
		c.Login, _, _ = strings.Cut(c.Email, "@")
	}
	return service.Identity{Provider: l.ID, Subject: t.Subject, Login: c.Login, Name: c.Name, Email: c.Email, EmailVerified: c.Verified, Avatar: secureURL(c.Picture)}, nil
}

// github keeps the numeric ID, because names can move to other people.
func (l *login) github(ctx context.Context, tok *oauth2.Token) (service.Identity, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, l.apiGH+"/user", nil)
	if err != nil {
		return service.Identity{}, err
	}
	r.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	r.Header.Set("Accept", "application/vnd.github+json")
	res, err := l.http.Do(r)
	if err != nil {
		return service.Identity{}, err
	}
	defer res.Body.Close()
	var u struct {
		ID     int64  `json:"id"`
		Login  string `json:"login"`
		Name   string `json:"name"`
		Avatar string `json:"avatar_url"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&u) != nil || u.ID == 0 {
		return service.Identity{}, errors.New("the profile is not available")
	}
	return service.Identity{Provider: l.ID, Subject: strconv.FormatInt(u.ID, 10), Login: u.Login, Name: u.Name, Avatar: secureURL(u.Avatar)}, nil
}

func secureURL(s string) string {
	if u, err := url.Parse(s); err != nil || u.Scheme != "https" {
		return ""
	}
	return s
}

func agentName(ua string) string {
	name, system := "Browser", ""
	for _, b := range [][2]string{{"Firefox/", "Firefox"}, {"Edg/", "Edge"}, {"OPR/", "Opera"}, {"YaBrowser/", "Yandex Browser"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"}} {
		if strings.Contains(ua, b[0]) {
			name = b[1]
			break
		}
	}
	for _, o := range [][2]string{{"Android", "Android"}, {"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Windows", "Windows"}, {"Mac OS X", "macOS"}, {"Linux", "Linux"}} {
		if strings.Contains(ua, o[0]) {
			system = o[1]
			break
		}
	}
	if system == "" {
		return name
	}
	return name + ", " + system
}

type loginData struct {
	Providers []Provider
	Next      string
	Fresh     bool
	Known     map[string]bool
}

func (p *page) login() error {
	fresh := p.query("fresh") == "1"
	if p.actor.User != nil && !fresh {
		return p.redirect(local(p.query("next")))
	}
	d := loginData{Providers: p.web.opt.Providers, Next: local(p.query("next")), Fresh: fresh}
	p.view.Bare = true
	return p.render("login", p.t("Sign in"), d)
}

func (p *page) logout() error {
	if err := p.ParseForm(); err != nil {
		return domain.ErrInvalid
	}
	if err := p.web.auth.CheckForm(p.Request, p.PostForm.Get("_csrf")); err != nil {
		return err
	}
	if s := sessionOf(p); s != nil {
		if err := p.web.svc.EndSession(p.ctx(), p.actor, s.ID); err != nil {
			return err
		}
	}
	p.web.auth.ClearCookie(p.w)
	p.w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	return p.redirect("/")
}
