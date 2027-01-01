// Package authn turns a cookie or a bearer token into an actor.
package authn

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

type Auth struct {
	svc     *service.Service
	cookie  string
	secure  bool
	host    string
	proxies []netip.Prefix
	limits  *Limiter
}

func New(svc *service.Service, proxies []netip.Prefix, perMinute int) *Auth {
	u, _ := url.Parse(svc.BaseURL())
	a := &Auth{svc: svc, cookie: "__Host-goish", secure: true, host: u.Host, proxies: proxies, limits: NewLimiter(perMinute)}
	if u.Scheme != "https" {
		a.cookie, a.secure = "goish", false
	}
	return a
}

type key int

const (
	actorKey key = iota
	sessionKey
	requestKey
	ipKey
)

func WithActor(ctx context.Context, a *service.Actor) context.Context {
	return context.WithValue(ctx, actorKey, a)
}

func Actor(ctx context.Context) *service.Actor {
	if a, ok := ctx.Value(actorKey).(*service.Actor); ok {
		return a
	}
	return nil
}

func Session(ctx context.Context) *db.Session {
	s, _ := ctx.Value(sessionKey).(*db.Session)
	return s
}

func WithRequest(ctx context.Context, id, ip string) context.Context {
	return context.WithValue(context.WithValue(ctx, requestKey, id), ipKey, ip)
}

func RequestID(ctx context.Context) string { s, _ := ctx.Value(requestKey).(string); return s }

func IP(ctx context.Context) string { s, _ := ctx.Value(ipKey).(string); return s }

// ClientIP trusts forwarded addresses only from configured proxies.
func (a *Auth) ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	trusted := func(s string) bool {
		ip, err := netip.ParseAddr(s)
		return err == nil && slices.ContainsFunc(a.proxies, func(p netip.Prefix) bool { return p.Contains(ip.Unmap()) })
	}
	hops := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(hops) - 1; i >= 0 && trusted(host); i-- {
		next := strings.TrimSpace(hops[i])
		if _, err := netip.ParseAddr(next); err != nil {
			break
		}
		host = next
	}
	return host
}

// Browser loads the session of a page; a wrong cookie simply means a guest.
func (a *Auth) Browser(r *http.Request) (*http.Request, error) {
	guest := service.Guest()
	guest.RequestID, guest.IP = RequestID(r.Context()), IP(r.Context())
	c, err := r.Cookie(a.cookie)
	if err != nil {
		return r.WithContext(WithActor(r.Context(), guest)), nil
	}
	row, err := a.svc.Session(r.Context(), c.Value)
	if err != nil {
		if domain.AsError(err).Status != http.StatusNotFound {
			return r, err
		}
		return r.WithContext(WithActor(r.Context(), guest)), nil
	}
	actor := &service.Actor{User: &row.User, Source: domain.SourceHuman, AuthAt: row.Session.AuthAt, RequestID: guest.RequestID, IP: guest.IP}
	return r.WithContext(context.WithValue(WithActor(r.Context(), actor), sessionKey, &row.Session)), nil
}

// CheckForm rejects writes that another site could have started.
func (a *Auth) CheckForm(r *http.Request, token string) error {
	bad := &domain.Error{Code: "csrf", Status: http.StatusForbidden, Message: "The page is outdated, reload it and try again"}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return bad
	}
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err != nil || u.Host != a.host {
			return bad
		}
	}
	s := Session(r.Context())
	if s == nil {
		return domain.ErrUnauthorized
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(s.Csrf)) != 1 {
		return bad
	}
	return nil
}

// API accepts a REST token or, for our own pages, the session with its CSRF token.
func (a *Auth) API(r *http.Request) (*http.Request, error) {
	if Actor(r.Context()) != nil {
		return r, nil
	}
	if secret, ok := Bearer(r); ok {
		actor, err := a.svc.TokenActor(r.Context(), secret, "api", IP(r.Context()))
		if err != nil {
			return r, err
		}
		actor.RequestID = RequestID(r.Context())
		return r.WithContext(WithActor(r.Context(), actor)), nil
	}
	r, err := a.Browser(r)
	if err != nil || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return r, err
	}
	return r, a.CheckForm(r, r.Header.Get("X-CSRF-Token"))
}

func Bearer(r *http.Request) (string, bool) {
	scheme, secret, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	return strings.TrimSpace(secret), ok && strings.EqualFold(scheme, "bearer") && secret != ""
}

func (a *Auth) SetCookie(w http.ResponseWriter, secret string) {
	http.SetCookie(w, &http.Cookie{Name: a.cookie, Value: secret, Path: "/", MaxAge: 30 * 24 * 3600, HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode})
}

func (a *Auth) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: a.cookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode})
}

func (a *Auth) Secure() bool { return a.secure }

// Limit counts requests of one person or one address.
func (a *Auth) Limit(r *http.Request) error {
	id := "ip:" + IP(r.Context())
	if actor := Actor(r.Context()); actor != nil && actor.User != nil {
		if actor.User.IsAdmin {
			return nil
		}
		id = "user:" + actor.User.ID.String()
	}
	return a.limits.Allow(id)
}

// Limiter forgets idle visitors, so its memory stays bounded.
type Limiter struct {
	mu    sync.Mutex
	rate  rate.Limit
	burst int
	seen  map[string]*visitor
	swept time.Time
}

type visitor struct {
	bucket *rate.Limiter
	at     time.Time
}

func NewLimiter(perMinute int) *Limiter {
	return &Limiter{rate: rate.Limit(float64(perMinute) / 60), burst: max(perMinute/4, 5), seen: map[string]*visitor{}, swept: time.Now()}
}

func (l *Limiter) Allow(id string) error {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.swept) > time.Minute {
		for k, v := range l.seen {
			if now.Sub(v.at) > 10*time.Minute {
				delete(l.seen, k)
			}
		}
		l.swept = now
	}
	v := l.seen[id]
	if v == nil {
		v = &visitor{bucket: rate.NewLimiter(l.rate, l.burst)}
		l.seen[id] = v
	}
	v.at = now
	if v.bucket.AllowN(now, 1) {
		return nil
	}
	wait := int(float64(1)/float64(l.rate)) + 1
	return domain.ErrRateLimited.With(map[string]any{"retry_after": wait})
}
