package githost

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type Entry struct {
	Info
	FullName    string `json:"full_name"`
	Description string `json:"description"`
}

func (c *Client) catalog(ctx context.Context, provider, method, path string, payload, out any) error {
	base := c.bases[provider]
	if base == "" {
		return ErrUnavailable
	}
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return ErrUnavailable
	}
	if key := c.token[provider]; key != "" {
		req.Header.Set("Authorization", "token "+key)
	}
	req.Header.Set("User-Agent", "goish")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ErrUnavailable
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(out)
}
func repoPath(r Repo) string {
	return "/repos/" + url.PathEscape(r.Owner) + "/" + url.PathEscape(r.Name)
}
func (c *Client) Lookup(ctx context.Context, r Repo) (Entry, error) {
	var entry Entry
	err := c.catalog(ctx, r.Provider, http.MethodGet, repoPath(r), nil, &entry)
	if err != nil || entry.ID <= 0 || !strings.EqualFold(entry.FullName, r.Owner+"/"+r.Name) {
		return Entry{}, ErrUnavailable
	}
	return entry, nil
}
func (c *Client) Search(ctx context.Context, provider, q string) ([]Entry, error) {
	var hits struct {
		Items []Entry `json:"items"`
		Data  []Entry `json:"data"`
	}
	path := "/search/repositories?per_page=8&q=" + url.QueryEscape(q+" in:name")
	if provider == Gitea {
		path = "/repos/search?limit=8&q=" + url.QueryEscape(q)
	}
	if err := c.catalog(ctx, provider, http.MethodGet, path, nil, &hits); err != nil {
		return nil, err
	}
	if provider == Gitea {
		return hits.Data, nil
	}
	return hits.Items, nil
}
func (c *Client) Preview(ctx context.Context, r Repo) ([]string, string) {
	var branches []struct {
		Name string `json:"name"`
	}
	var names []string
	if c.catalog(ctx, r.Provider, http.MethodGet, repoPath(r)+"/branches?per_page=15&limit=15", nil, &branches) == nil {
		for _, b := range branches[:min(15, len(branches))] {
			names = append(names, b.Name)
		}
	}
	var readme struct {
		Content string `json:"content"`
	}
	path := "/readme"
	if r.Provider == Gitea {
		path = "/contents/README.md"
	}
	if c.catalog(ctx, r.Provider, http.MethodGet, repoPath(r)+path, nil, &readme) != nil {
		return names, ""
	}
	text, err := base64.StdEncoding.DecodeString(readme.Content)
	if err != nil {
		return names, ""
	}
	return names, string(text)
}

// EnsurePushHook never replaces an unrelated hook. On retry, test the same endpoint.
func (c *Client) EnsurePushHook(ctx context.Context, r Repo, callback, secret string) error {
	if c.token[r.Provider] == "" || secret == "" || !strings.HasPrefix(callback, "https://") {
		return ErrUnavailable
	}
	type hook struct {
		ID     int64 `json:"id"`
		Active bool  `json:"active"`
		Config struct {
			URL string `json:"url"`
		} `json:"config"`
	}
	path := repoPath(r) + "/hooks"
	var existing []hook
	if err := c.catalog(ctx, r.Provider, http.MethodGet, path+"?limit=100&per_page=100", nil, &existing); err != nil {
		return err
	}
	var target hook
	for _, h := range existing {
		if h.Config.URL == callback {
			target = h
			break
		}
	}
	if target.ID == 0 {
		if len(existing) >= 100 {
			return ErrUnavailable
		}
		payload := map[string]any{"active": true, "events": []string{"push", "pull_request"}, "config": map[string]string{"url": callback, "content_type": "json", "secret": secret, "insecure_ssl": "0"}}
		if r.Provider == GitHub {
			payload["name"] = "web"
		} else {
			payload["type"] = "gitea"
		}
		if err := c.catalog(ctx, r.Provider, http.MethodPost, path, payload, &target); err != nil {
			return err
		}
	}
	if target.ID <= 0 || !target.Active || target.Config.URL != callback {
		return ErrUnavailable
	}
	test := "/pings"
	if r.Provider == Gitea {
		test = "/tests"
	}
	return c.catalog(ctx, r.Provider, http.MethodPost, path+"/"+strconv.FormatInt(target.ID, 10)+test, nil, nil)
}
