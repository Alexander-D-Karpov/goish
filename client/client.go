// Package client talks to the goish REST API with nothing but the standard library.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	base  string
	token string
	http  *http.Client
	tries int
}

type Option func(*Client)

func WithHTTP(c *http.Client) Option { return func(x *Client) { x.http = c } }

// WithRetries sets how often a safe read or a keyed write is repeated.
func WithRetries(n int) Option { return func(x *Client) { x.tries = max(1, n) } }

// New takes the address of the tracker and a token of the REST kind.
func New(baseURL, token string, opts ...Option) *Client {
	c := &Client{base: strings.TrimRight(baseURL, "/") + "/api/v1", token: token, http: &http.Client{Timeout: 30 * time.Second}, tries: 3}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Error is an answer of the tracker; compare Code, not Message.
type Error struct {
	Status     int
	Code       string            `json:"code"`
	Message    string            `json:"message"`
	Fields     map[string]string `json:"fields"`
	Details    map[string]any    `json:"details"`
	RequestID  string            `json:"request_id"`
	Retryable  bool              `json:"retryable"`
	RetryAfter time.Duration     `json:"-"`
}

func (e *Error) Error() string { return fmt.Sprintf("goish: %s: %s", e.Code, e.Message) }

// Code returns the error code or an empty string for other errors.
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

type request struct {
	method, path string
	query        url.Values
	body         any
	version      int64
	key          string
}

// NewKey returns a UUID for one intention; reuse it to repeat the same command safely.
func NewKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type keyName struct{}

// WithKey fixes the idempotency key of the next write made with this context.
func WithKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, keyName{}, key)
}

func (c *Client) do(ctx context.Context, r request, out any) error {
	var body []byte
	if r.body != nil {
		var err error
		if body, err = json.Marshal(r.body); err != nil {
			return err
		}
	}
	if r.method == http.MethodPost {
		if r.key, _ = ctx.Value(keyName{}).(string); r.key == "" {
			r.key = NewKey()
		}
	}
	safe := r.method == http.MethodGet || r.key != ""
	for try := 1; ; try++ {
		err := c.once(ctx, r, body, out)
		var e *Error
		wait := time.Duration(try*try) * 200 * time.Millisecond
		if errors.As(err, &e) {
			if e.Status != http.StatusTooManyRequests && e.Status < 500 {
				return err
			}
			wait = max(wait, e.RetryAfter)
		}
		if err == nil || !safe || try >= c.tries || wait > time.Minute {
			return err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *Client) once(ctx context.Context, r request, body []byte, out any) error {
	u := c.base + r.path
	if len(r.query) > 0 {
		u += "?" + r.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.method, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.version > 0 {
		req.Header.Set("If-Match", strconv.Quote(strconv.FormatInt(r.version, 10)))
	}
	if r.key != "" {
		req.Header.Set("Idempotency-Key", r.key)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var p struct{ Error *Error }
		if json.Unmarshal(b, &p) != nil || p.Error == nil {
			p.Error = &Error{Code: "http", Message: res.Status}
		}
		p.Error.Status = res.StatusCode
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil {
			p.Error.RetryAfter = time.Duration(s) * time.Second
		}
		return p.Error
	}
	if out == nil || len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, out)
}

func get[T any](ctx context.Context, c *Client, path string, q url.Values) (T, error) {
	var out T
	return out, c.do(ctx, request{method: http.MethodGet, path: path, query: q}, &out)
}

func send[T any](ctx context.Context, c *Client, method, path string, version int64, body any) (T, error) {
	var out T
	return out, c.do(ctx, request{method: method, path: path, version: version, body: body}, &out)
}

func at(parts ...string) string {
	out := ""
	for _, p := range parts {
		out += "/" + url.PathEscape(p)
	}
	return out
}

func (c *Client) Me(ctx context.Context) (Profile, error) { return get[Profile](ctx, c, "/me", nil) }

// Projects finds projects by key, name or description.
func (c *Client) Projects(ctx context.Context, search string) ([]ProjectView, error) {
	l, err := get[ProjectViewList](ctx, c, "/projects", url.Values{"q": {search}})
	return l.Items, err
}

func (c *Client) Project(ctx context.Context, key string) (ProjectView, error) {
	return get[ProjectView](ctx, c, at("projects", key), nil)
}

func (c *Client) CreateProject(ctx context.Context, in CreateProject) (ProjectView, error) {
	return send[ProjectView](ctx, c, http.MethodPost, "/projects", 0, in)
}

func (c *Client) Statuses(ctx context.Context, key string) ([]Status, error) {
	l, err := get[StatusList](ctx, c, at("projects", key, "statuses"), nil)
	return l.Items, err
}

func (c *Client) Board(ctx context.Context, key string) (Board, error) {
	return get[Board](ctx, c, at("projects", key, "board"), nil)
}

// Issues walks every page; use the filter names of the web interface.
func (c *Client) Issues(ctx context.Context, filter url.Values) iter.Seq2[Card, error] {
	return func(yield func(Card, error) bool) {
		q := url.Values{}
		for k, v := range filter {
			q[k] = v
		}
		for {
			p, err := get[Page](ctx, c, "/issues", q)
			if err != nil {
				yield(Card{}, err)
				return
			}
			for _, i := range p.Items {
				if !yield(i, nil) {
					return
				}
			}
			if p.NextCursor == "" {
				return
			}
			q.Set("cursor", p.NextCursor)
		}
	}
}

func (c *Client) Issue(ctx context.Context, ref string) (Detail, error) {
	return get[Detail](ctx, c, at("issues", ref), nil)
}

func (c *Client) Resolve(ctx context.Context, text, project string) (Resolution, error) {
	return get[Resolution](ctx, c, "/resolve", url.Values{"q": {text}, "project": {project}})
}

func (c *Client) Search(ctx context.Context, text string) (SearchResult, error) {
	return get[SearchResult](ctx, c, "/search", url.Values{"q": {text}})
}

// Report sends a problem to the inbox of a project; one line is enough.
func (c *Client) Report(ctx context.Context, project string, in SubmitReport) (Receipt, error) {
	return send[Receipt](ctx, c, http.MethodPost, at("projects", project, "reports"), 0, in)
}

func (c *Client) CreateIssue(ctx context.Context, project string, in CreateIssue) (IssueRef, error) {
	return send[IssueRef](ctx, c, http.MethodPost, at("projects", project, "issues"), 0, in)
}

func (c *Client) UpdateIssue(ctx context.Context, ref string, version int64, in UpdateIssue) (IssueRef, error) {
	return send[IssueRef](ctx, c, http.MethodPatch, at("issues", ref), version, in)
}

func (c *Client) SetPriority(ctx context.Context, ref string, version int64, priority, reason string) (IssueRef, error) {
	return send[IssueRef](ctx, c, http.MethodPut, at("issues", ref, "priority"), version, SetPriority{Priority: priority, Reason: &reason})
}

func (c *Client) SetEstimate(ctx context.Context, ref string, version int64, in Estimate) (IssueRef, error) {
	return send[IssueRef](ctx, c, http.MethodPut, at("issues", ref, "estimate"), version, in)
}

func (c *Client) Move(ctx context.Context, ref string, version int64, in Move) (Moved, error) {
	return send[Moved](ctx, c, http.MethodPost, at("issues", ref, "move"), version, in)
}

func (c *Client) ClaimNext(ctx context.Context, project string, in ClaimNext) (Claimed, error) {
	in.Project = project
	return send[Claimed](ctx, c, http.MethodPost, at("projects", project, "issues", "claim-next"), 0, in)
}

func (c *Client) Comment(ctx context.Context, ref, body string) (CommentRef, error) {
	return send[CommentRef](ctx, c, http.MethodPost, at("issues", ref, "comments"), 0, AddComment{Body: body})
}

func (c *Client) Comments(ctx context.Context, ref string) ([]CommentView, error) {
	l, err := get[CommentViewList](ctx, c, at("issues", ref, "comments"), nil)
	return l.Items, err
}

func (c *Client) Activity(ctx context.Context, ref string) ([]ActivityView, error) {
	l, err := get[ActivityViewList](ctx, c, at("issues", ref, "activity"), nil)
	return l.Items, err
}

func (c *Client) AddChecklist(ctx context.Context, ref string, items ...string) ([]ItemRef, error) {
	l, err := send[ItemRefList](ctx, c, http.MethodPost, at("issues", ref, "checklist"), 0, map[string]any{"items": items})
	return l.Items, err
}

func (c *Client) CheckItem(ctx context.Context, id string, done bool) (ItemRef, error) {
	return send[ItemRef](ctx, c, http.MethodPatch, at("checklist", id), 0, map[string]any{"done": done})
}

func (c *Client) Link(ctx context.Context, ref string, in LinkInput) (LinkRef, error) {
	return send[LinkRef](ctx, c, http.MethodPost, at("issues", ref, "links"), 0, in)
}

func (c *Client) Analysis(ctx context.Context, ref string) (AnalysisView, error) {
	return get[AnalysisView](ctx, c, at("issues", ref, "analysis"), nil)
}
