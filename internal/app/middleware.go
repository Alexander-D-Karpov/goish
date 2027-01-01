package app

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/metrics"
)

// recorder remembers what a handler answered without hiding streaming support.
type recorder struct {
	http.ResponseWriter
	status int
	route  string
}

func (r *recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *recorder) Route(pattern string) { r.route = pattern }

var safeID = regexp.MustCompile(`^[\w-]{8,64}$`)

// wrap adds request IDs, logs, metrics and headers that every answer needs.
func (a *App) wrap(auth *authn.Auth, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		began := time.Now()
		id := r.Header.Get("X-Request-ID")
		if !safeID.MatchString(id) {
			id = uuid.NewString()
		}
		h := w.Header()
		h.Set("X-Request-ID", id)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=()")
		if auth.Secure() {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		rec := &recorder{ResponseWriter: w}
		r = r.WithContext(authn.WithRequest(r.Context(), id, auth.ClientIP(r)))
		defer func() {
			if p := recover(); p != nil {
				if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(p)
				}
				a.Log.ErrorContext(r.Context(), "request panicked", "request_id", id, "panic", p)
				if rec.status == 0 {
					http.Error(rec, "Something went wrong on the server", http.StatusInternalServerError)
				}
			}
			a.record(rec, r, id, time.Since(began))
		}()
		next.ServeHTTP(rec, r)
	})
}

func (a *App) record(rec *recorder, r *http.Request, id string, took time.Duration) {
	route := rec.route
	if route == "" {
		route = r.Pattern
	}
	if _, path, ok := strings.Cut(route, " "); ok {
		route = path
	}
	if route == "" {
		route = "other"
	}
	status := max(rec.status, http.StatusOK)
	metrics.Requests.WithLabelValues(route, method(r.Method), metrics.Class(status)).Inc()
	if route != "/api/v1/events" && route != "/api/v1/events/ws" {
		metrics.Duration.WithLabelValues(route, method(r.Method)).Observe(took.Seconds())
	}
	if route == "/livez" || route == "/readyz" || strings.HasPrefix(route, "/assets") {
		return
	}
	a.Log.InfoContext(r.Context(), "request", "request_id", id, "method", method(r.Method), "route", route, "status", status, "ms", took.Milliseconds())
}

// method keeps the label list closed whatever a client sends.
func method(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return m
	}
	return "OTHER"
}
