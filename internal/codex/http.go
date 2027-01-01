package codex

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

const maxRequest = 16 << 20

// Handler is reachable only inside the container network and only with the shared secret.
func (a *Analyst) Handler(secret string) http.Handler {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any, err error) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			v = AsProblem(err)
		}
		_ = json.NewEncoder(w).Encode(v)
	}
	quick := func(r *http.Request) (context.Context, context.CancelFunc) {
		return context.WithTimeout(r.Context(), 30*time.Second)
	}
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := quick(r)
		defer cancel()
		reply(w, a.Status(ctx), nil)
	})
	mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := quick(r)
		defer cancel()
		l, err := a.StartLogin(ctx)
		reply(w, l, err)
	})
	mux.HandleFunc("GET /login/{id}", func(w http.ResponseWriter, r *http.Request) {
		l, err := a.LoginState(r.PathValue("id"))
		reply(w, l, err)
	})
	mux.HandleFunc("DELETE /login/{id}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := quick(r)
		defer cancel()
		reply(w, struct{}{}, a.CancelLogin(ctx, r.PathValue("id")))
	})
	mux.HandleFunc("POST /key", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := quick(r)
		defer cancel()
		var in struct{ Key string }
		if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil || in.Key == "" {
			reply(w, nil, &Problem{Code: Failed, Text: "The key was not accepted"})
			return
		}
		reply(w, struct{}{}, a.Key(ctx, in.Key))
	})
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := quick(r)
		defer cancel()
		reply(w, struct{}{}, a.Logout(ctx))
	})
	mux.HandleFunc("POST /search", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Query string `json:"query"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 2048)).Decode(&in) != nil {
			reply(w, nil, &Problem{Code: Failed, Text: "The request cannot be read"})
			return
		}
		hits, err := webSearch(r.Context(), in.Query)
		if err != nil {
			reply(w, nil, &Problem{Code: Failed, Text: "Web search unavailable"})
			return
		}
		reply(w, hits, nil)
	})
	mux.HandleFunc("POST /run", func(w http.ResponseWriter, r *http.Request) {
		var in Request
		if json.NewDecoder(io.LimitReader(r.Body, maxRequest)).Decode(&in) != nil {
			reply(w, nil, &Problem{Code: Failed, Text: "The request cannot be read"})
			return
		}
		out, err := a.Run(r.Context(), in)
		reply(w, out, err)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.URL.Path != "/livez" && subtle.ConstantTimeCompare([]byte(sent), []byte(secret)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// Client is the tracker's side of the same door.
type Client struct {
	base, secret string
	http         *http.Client
}

func NewClient(base, secret string) *Client {
	return &Client{base: base, secret: secret, http: &http.Client{Timeout: 330 * time.Second, Transport: &http.Transport{Proxy: nil, MaxIdleConns: 4, IdleConnTimeout: time.Minute}}}
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	if c.base == "" {
		return errGone
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+c.secret)
	res, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return &Problem{Code: Timeout, Text: "Codex did not answer in time"}
		}
		return errGone
	}
	defer res.Body.Close()
	d := json.NewDecoder(io.LimitReader(res.Body, maxRequest))
	if res.StatusCode != http.StatusOK {
		p := &Problem{}
		if d.Decode(p) != nil || p.Code == "" {
			return errGone
		}
		return p
	}
	return d.Decode(out)
}

func (c *Client) Status(ctx context.Context) Status {
	var s Status
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	if err := c.call(ctx, http.MethodGet, "/status", nil, &s); err != nil {
		return Status{Error: AsProblem(err).Text, Models: []Model{}, Limits: []Window{}}
	}
	return s
}

func (c *Client) Run(ctx context.Context, r Request) (Result, error) {
	var out Result
	return out, c.call(ctx, http.MethodPost, "/run", r, &out)
}

func (c *Client) StartLogin(ctx context.Context) (Login, error) {
	var l Login
	return l, c.call(ctx, http.MethodPost, "/login", nil, &l)
}

func (c *Client) LoginState(ctx context.Context, id string) (Login, error) {
	var l Login
	return l, c.call(ctx, http.MethodGet, "/login/"+id, nil, &l)
}

func (c *Client) CancelLogin(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/login/"+id, nil, &struct{}{})
}

func (c *Client) Key(ctx context.Context, key string) error {
	return c.call(ctx, http.MethodPost, "/key", map[string]string{"Key": key}, &struct{}{})
}

func (c *Client) Logout(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/logout", nil, &struct{}{})
}
