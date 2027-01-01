package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/files"
	"go.akarpov.ru/goish/internal/service"
)

func sessionOf(p *page) *db.Session { return authn.Session(p.ctx()) }

// do lets every form work without scripts: it repeats the form as a call to our own REST API.
func (p *page) do() error {
	p.Body = http.MaxBytesReader(p.w, p.Body, 5*files.MaxFile+2<<20)
	if err := p.ParseMultipartForm(4 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		return domain.ErrTooLarge
	}
	if p.MultipartForm != nil {
		defer func() { _ = p.MultipartForm.RemoveAll() }()
	}
	if err := p.web.auth.CheckForm(p.Request, p.PostForm.Get("_csrf")); err != nil {
		return p.answer(problemOf(p, err), nil)
	}
	ids, err := p.uploads()
	if err != nil {
		return p.answer(problemOf(p, err), nil)
	}
	body, err := formBody(p.PostForm, ids)
	if err != nil {
		return p.answer(problemOf(p, err), nil)
	}
	method := strings.ToUpper(p.PathValue("method"))
	r, err := http.NewRequestWithContext(p.ctx(), method, "/api/v1/"+(&url.URL{Path: p.PathValue("path")}).EscapedPath(), bytes.NewReader(body))
	if err != nil {
		return domain.ErrInvalid
	}
	r.Header.Set("Accept-Language", p.Header.Get("Accept-Language"))
	r.Header.Set("User-Agent", p.UserAgent())
	if k := p.PostForm.Get("_key"); k != "" && method == http.MethodPost {
		r.Header.Set("Idempotency-Key", k)
	}
	if v := p.PostForm.Get("_version"); v != "" {
		r.Header.Set("If-Match", strconv.Quote(v))
	}
	rec := httptest.NewRecorder()
	p.web.api.Routes().ServeHTTP(rec, r)
	return p.answer(rec, p.PostForm)
}

func problemOf(p *page, err error) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	p.web.api.Fail(rec, p.Request, err)
	return rec
}

var placeholder = regexp.MustCompile(`\{(\w+)\}`)

func (p *page) answer(rec *httptest.ResponseRecorder, form url.Values) error {
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	next := ""
	if form.Get("_next") != "" {
		next = local(placeholder.ReplaceAllStringFunc(form.Get("_next"), func(m string) string {
			v, _ := out[m[1:len(m)-1]].(string)
			return url.PathEscape(v)
		}))
	}
	if strings.Contains(p.Header.Get("Accept"), "application/json") {
		h := p.w.Header()
		for _, name := range []string{"Content-Type", "ETag", "Retry-After"} {
			if v := rec.Header().Get(name); v != "" {
				h.Set(name, v)
			}
		}
		h.Set("Cache-Control", "no-store")
		if next != "" {
			h.Set("X-Next", next)
		}
		p.w.WriteHeader(rec.Code)
		_, _ = p.w.Write(rec.Body.Bytes())
		return nil
	}
	if rec.Code < 300 {
		if next == "" {
			next = local(refererPath(p))
		}
		return p.redirect(next)
	}
	e, _ := out["error"].(map[string]any)
	code, _ := e["code"].(string)
	message, _ := e["message"].(string)
	if code == "fresh_login_required" {
		return p.redirect("/login?fresh=1&next=" + url.QueryEscape(local(refererPath(p))))
	}
	return &domain.Error{Code: code, Status: rec.Code, Message: message}
}

func refererPath(p *page) string {
	if u, err := url.Parse(p.Referer()); err == nil {
		return u.RequestURI()
	}
	return "/"
}

// uploads stores attached files first, so the command only receives their IDs.
func (p *page) uploads() ([]string, error) {
	if p.MultipartForm == nil {
		return nil, nil
	}
	var ids []string
	for _, h := range p.MultipartForm.File["file"] {
		if h.Filename == "" || h.Size == 0 {
			continue
		}
		id, err := p.upload(h)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (p *page) upload(h *multipart.FileHeader) (string, error) {
	src, err := h.Open()
	if err != nil {
		return "", err
	}
	defer src.Close()
	f, err := p.web.store.Save(p.ctx(), h.Filename, io.LimitReader(src, files.MaxFile+1))
	if err != nil {
		return "", err
	}
	v, err := p.web.svc.SaveUpload(p.ctx(), p.actor, f)
	if err != nil {
		_ = p.web.store.Delete(f.Key)
	}
	return v.ID.String(), err
}

// formBody reads the type of a field from its name: "limit:n", "done:b", "labels:l", "due_on:o".
func formBody(form url.Values, ids []string) ([]byte, error) {
	out := map[string]any{}
	for name, values := range form {
		// Browsers send an empty "file" value when nobody chose a file.
		if strings.HasPrefix(name, "_") || name == "file" {
			continue
		}
		field, kind, _ := strings.Cut(name, ":")
		last := values[len(values)-1]
		var v any = last
		switch kind {
		case "n":
			if last == "" {
				continue
			}
			n, err := strconv.ParseFloat(strings.ReplaceAll(last, ",", "."), 64)
			if err != nil {
				return nil, domain.Invalid(field, "This value has a wrong type")
			}
			v = n
		case "h":
			if last == "" {
				continue
			}
			n, err := strconv.ParseFloat(strings.ReplaceAll(last, ",", "."), 64)
			if err != nil {
				return nil, domain.Invalid(field, "This value has a wrong type")
			}
			v = int(n*60 + .5)
		case "b":
			v = last == "1" || last == "on" || last == "true"
		case "slots":
			v = values
		case "l":
			v = filled(values)
		case "lines":
			v = filled(strings.Split(strings.ReplaceAll(last, "\r", ""), "\n"))
		case "words":
			v = filled(strings.FieldsFunc(last, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }))
		case "o":
			if last == "" {
				continue
			}
		case "null":
			if last == "" {
				v = nil
			}
		case "scopes":
			v = filled(strings.Fields(strings.Join(values, " ")))
		case "fields":
			v = templateFields(last)
		case "tree":
			v = json.RawMessage(last)
		}
		put(out, strings.Split(field, "."), v)
	}
	if len(ids) > 0 {
		out["files"] = ids
	}
	return json.Marshal(out)
}

// templateFields reads "Question | hint" lines of a report form.
func templateFields(text string) []service.TemplateField {
	out := []service.TemplateField{}
	for _, line := range filled(strings.Split(text, "\n")) {
		name, hint, _ := strings.Cut(line, "|")
		out = append(out, service.TemplateField{Name: strings.TrimSpace(name), Hint: strings.TrimSpace(hint)})
	}
	return out
}

func filled(in []string) []string {
	out := []string{}
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func put(out map[string]any, path []string, v any) {
	for _, p := range path[:len(path)-1] {
		next, ok := out[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			out[p] = next
		}
		out = next
	}
	out[path[len(path)-1]] = v
}
