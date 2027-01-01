// Package httpapi is the versioned REST surface; the routes also describe themselves in OpenAPI.
package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/files"
	"go.akarpov.ru/goish/internal/i18n"
	"go.akarpov.ru/goish/internal/live"
	"go.akarpov.ru/goish/internal/service"
)

const maxBody = 1 << 20

type API struct {
	svc    *service.Service
	auth   *authn.Auth
	store  *files.Store
	hub    *live.Hub
	log    *slog.Logger
	mux    *http.ServeMux
	routes []route
	codex  *codex.Admin
}

func New(svc *service.Service, auth *authn.Auth, store *files.Store, hub *live.Hub, codex *codex.Admin, log *slog.Logger) *API {
	a := &API{svc: svc, auth: auth, store: store, hub: hub, codex: codex, log: log, mux: http.NewServeMux()}
	a.register()
	a.mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) { a.fail(w, r, domain.ErrNotFound) })
	return a
}

// ServeHTTP authenticates once and lets every route check its own permission.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r, err := a.auth.API(r)
	if err == nil {
		err = a.auth.Limit(r)
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.mux.ServeHTTP(w, r)
	if named, ok := w.(interface{ Route(string) }); ok {
		named.Route(r.Pattern)
	}
}

func (a *API) Routes() http.Handler { return a.mux }

// call is what a handler sees of one request.
type call struct {
	*http.Request
	svc   *service.Service
	actor *service.Actor
}

func (c *call) key() string { return strings.ToUpper(c.PathValue("key")) }

func (c *call) ref() string { return c.PathValue("ref") }

func (c *call) id() uuid.UUID { return c.uuid("id") }

func (c *call) uuid(name string) uuid.UUID {
	id, _ := uuid.Parse(c.PathValue(name))
	return id
}

func (c *call) query(name string) string { return c.URL.Query().Get(name) }

func (c *call) number(name string) int {
	n, _ := strconv.Atoi(c.query(name))
	return n
}

type none struct{}

type route struct {
	method, path, summary string
	in, out               reflect.Type
	params                []string
	status                int
	versioned             bool
	browser               bool
}

type option func(*route)

func created(r *route)   { r.status = http.StatusCreated }
func versioned(r *route) { r.versioned = true }
func browser(r *route)   { r.browser = true }

func params(names ...string) option { return func(r *route) { r.params = names } }

// add registers a typed handler; the same types produce the public contract.
func add[In, Out any](a *API, method, path, summary string, fn func(*call, In) (Out, error), opts ...option) {
	rt := route{method: method, path: path, summary: summary, in: reflect.TypeFor[In](), out: reflect.TypeFor[Out](), status: http.StatusOK}
	if rt.out == reflect.TypeFor[none]() {
		rt.status = http.StatusNoContent
	}
	for _, o := range opts {
		o(&rt)
	}
	a.routes = append(a.routes, rt)
	a.mux.HandleFunc(method+" /api/v1"+path, func(w http.ResponseWriter, r *http.Request) {
		var in In
		actor := *authn.Actor(r.Context())
		if rt.browser && actor.Grant != nil {
			a.fail(w, r, domain.ErrForbidden)
			return
		}
		for _, name := range []string{"id", "status"} {
			if v := r.PathValue(name); v != "" && uuid.Validate(v) != nil {
				a.fail(w, r, domain.ErrNotFound)
				return
			}
		}
		if err := a.read(w, r, rt, &in, &actor); err != nil {
			a.fail(w, r, err)
			return
		}
		out, err := fn(&call{r, a.svc, &actor}, in)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		a.write(w, rt.status, out)
	})
}

func (a *API) read(w http.ResponseWriter, r *http.Request, rt route, in any, actor *service.Actor) error {
	if r.Method == http.MethodGet {
		return nil
	}
	actor.Target = r.Method + " " + r.URL.Path
	if k := r.Header.Get("Idempotency-Key"); k != "" {
		id, err := uuid.Parse(k)
		if err != nil {
			return &domain.Error{Code: "bad_request", Status: 400, Message: "Idempotency-Key must be a UUID"}
		}
		actor.Key = id
	}
	if rt.in != reflect.TypeFor[none]() {
		limit := int64(maxBody)
		if rt.in == reflect.TypeFor[service.ChatInput]() {
			limit = service.MaxChatBody
		}
		if err := decode(http.MaxBytesReader(w, r.Body, limit), in); err != nil {
			return err
		}
	}
	if !rt.versioned {
		return nil
	}
	field := reflect.ValueOf(in).Elem().FieldByName("Version")
	tag := strings.Trim(strings.TrimPrefix(r.Header.Get("If-Match"), "W/"), `"`)
	if tag == "" {
		if field.Int() == 0 {
			return domain.ErrPrecondition
		}
		return nil
	}
	version, err := strconv.ParseInt(tag, 10, 64)
	if err != nil {
		return domain.ErrStale
	}
	field.SetInt(version)
	return nil
}

func decode(body io.Reader, in any) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return domain.ErrTooLarge
	}
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte("{}")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err = d.Decode(in); err == nil && d.More() {
		err = errors.New("more than one value")
	}
	var wrong *json.UnmarshalTypeError
	var app *domain.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &app):
		return app
	case errors.As(err, &wrong):
		return domain.Invalid(wrong.Field, "This value has a wrong type")
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return domain.Invalid(strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), `"`), "This field cannot be set here")
	}
	return &domain.Error{Code: "bad_request", Status: 400, Message: "The request is not valid JSON"}
}

func (a *API) write(w http.ResponseWriter, status int, out any) {
	w.Header().Set("Cache-Control", "private, no-store")
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	if v := reflect.Indirect(reflect.ValueOf(out)); v.Kind() == reflect.Struct {
		if f := v.FieldByName("Version"); f.IsValid() && f.CanInt() && f.Int() > 0 {
			w.Header().Set("ETag", fmt.Sprintf(`"%d"`, f.Int()))
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}

type problem struct {
	Error problemBody `json:"error"`
}

type problemBody struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	Fields    map[string]string `json:"fields,omitempty"`
	Details   map[string]any    `json:"details,omitempty"`
	RequestID string            `json:"request_id"`
	Retryable bool              `json:"retryable"`
}

// Lang follows the profile first and the browser second.
func Lang(r *http.Request) string {
	chosen := ""
	if a := authn.Actor(r.Context()); a != nil && a.User != nil {
		chosen = a.User.Lang
	}
	return i18n.Pick(chosen, r.Header.Get("Accept-Language"))
}

func (a *API) fail(w http.ResponseWriter, r *http.Request, err error) {
	e := domain.AsError(err)
	if e.Status >= 500 && r.Context().Err() == nil {
		a.log.ErrorContext(r.Context(), "request failed", "request_id", authn.RequestID(r.Context()), "error", err)
	}
	lang := Lang(r)
	body := problemBody{Code: e.Code, Message: i18n.T(lang, e.Message, e.Args...), Details: e.Details, RequestID: authn.RequestID(r.Context()), Retryable: e.Retryable}
	for field := range e.Fields {
		if body.Fields == nil {
			body.Fields = map[string]string{}
		}
		body.Fields[field] = body.Message
	}
	if after, ok := e.Details["retry_after"].(int); ok {
		w.Header().Set("Retry-After", strconv.Itoa(after))
	}
	if e.Status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="goish"`)
	}
	a.write(w, e.Status, problem{body})
}

// Fail lets pages answer with the same error format.
func (a *API) Fail(w http.ResponseWriter, r *http.Request, err error) { a.fail(w, r, err) }
