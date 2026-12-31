package githost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var ErrUnavailable = errors.New("git host is not available")

const maxAnswer = 8 << 20

// Repo names one repository on one host.
type Repo struct {
	Provider string
	Owner    string
	Name     string
}

type Info struct {
	ID      int64  `json:"id"`
	Private bool   `json:"private"`
	Branch  string `json:"default_branch"`
}

// Client reads repositories with read-only tokens that never leave the server.
type Client struct {
	http  *http.Client
	bases map[string]string
	token map[string]string
}

func NewClient(giteaURL, giteaToken, githubToken string) *Client {
	return &Client{
		http:  &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		bases: map[string]string{Gitea: strings.TrimRight(giteaURL, "/") + "/api/v1", GitHub: "https://api.github.com"},
		token: map[string]string{Gitea: giteaToken, GitHub: githubToken},
	}
}

// SetBase points a provider at a test server.
func (c *Client) SetBase(provider, base string) { c.bases[provider] = base }

// open sends one request and hands over the body of a successful answer.
func (c *Client) open(ctx context.Context, r Repo, path string, query url.Values, accept string) (io.ReadCloser, error) {
	u := c.bases[r.Provider] + "/repos/" + url.PathEscape(r.Owner) + "/" + url.PathEscape(r.Name) + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "goish")
	if t := c.token[r.Provider]; t != "" {
		req.Header.Set("Authorization", "token "+t)
	}
	res, err := c.http.Do(req)
	if err == nil && res.StatusCode == http.StatusFound && r.Provider == GitHub {
		res, err = c.follow(ctx, res)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, res.StatusCode)
	}
	return res.Body, nil
}

// follow goes only to the download host of GitHub and leaves the token behind.
func (c *Client) follow(ctx context.Context, from *http.Response) (*http.Response, error) {
	_ = from.Body.Close()
	to, err := from.Location()
	if err != nil {
		return nil, err
	}
	if to.Scheme != "https" || to.Host != "codeload.github.com" {
		return nil, errors.New("unexpected redirect")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, to.String(), nil)
	if err != nil {
		return nil, err
	}
	return c.http.Do(req)
}

func (c *Client) get(ctx context.Context, r Repo, path string, query url.Values, out any) error {
	body, err := c.open(ctx, r, path, query, "application/json")
	if err != nil {
		return err
	}
	defer body.Close()
	return json.NewDecoder(io.LimitReader(body, maxAnswer)).Decode(out)
}

func (c *Client) Info(ctx context.Context, r Repo) (Info, error) {
	var i Info
	return i, c.get(ctx, r, "", nil, &i)
}

// Head resolves a branch to a full commit hash.
func (c *Client) Head(ctx context.Context, r Repo, branch string) (string, error) {
	list, err := c.Commits(ctx, r, branch, "", 1)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "", ErrUnavailable
	}
	return list[0].SHA, nil
}

// Commits lists the newest commits of a branch, all or only those that touch a path.
func (c *Client) Commits(ctx context.Context, r Repo, branch, path string, limit int) ([]Commit, error) {
	var rows []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
			Author  struct {
				Name string    `json:"name"`
				Date time.Time `json:"date"`
			} `json:"author"`
		} `json:"commit"`
	}
	q := url.Values{"sha": {branch}, "limit": {fmt.Sprint(limit)}, "per_page": {fmt.Sprint(limit)}}
	if r.Provider == Gitea {
		q.Set("stat", "false")
	}
	if path != "" {
		q.Set("path", path)
	}
	if err := c.get(ctx, r, "/commits", q, &rows); err != nil {
		return nil, err
	}
	out := make([]Commit, len(rows))
	for n, row := range rows {
		out[n] = Commit{row.SHA, row.Commit.Message, row.Commit.Author.Name, row.Commit.Author.Date}
	}
	return out, nil
}

// Archive streams a gzipped tar of one revision.
func (c *Client) Archive(ctx context.Context, r Repo, sha string) (io.ReadCloser, error) {
	path := "/tarball/" + url.PathEscape(sha)
	if r.Provider == Gitea {
		path = "/archive/" + url.PathEscape(sha) + ".tar.gz"
	}
	return c.open(ctx, r, path, nil, "*/*")
}

// Diff returns a commit as a patch.
func (c *Client) Diff(ctx context.Context, r Repo, sha string) (string, error) {
	path, accept := "/commits/"+url.PathEscape(sha), "application/vnd.github.diff"
	if r.Provider == Gitea {
		path, accept = "/git/commits/"+url.PathEscape(sha)+".diff", "text/plain"
	}
	body, err := c.open(ctx, r, path, nil, accept)
	if err != nil {
		return "", err
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, 1<<20))
	return string(b), err
}
