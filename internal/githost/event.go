// Package githost talks to Gitea and GitHub: webhooks in, repository files out.
package githost

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const (
	Gitea  = "gitea"
	GitHub = "github"
)

var (
	ErrSignature = errors.New("webhook signature does not match")
	ErrIgnored   = errors.New("webhook event is not used")
)

type Commit struct {
	SHA     string
	Message string
	Author  string
	Time    time.Time
}

type Pull struct {
	Number int32
	Title  string
	Body   string
	URL    string
	State  string
	Author string
	Branch string
}

type Checks struct{ Branch, State string }

type Release struct{ Name, URL string }

// Event is one webhook in the same shape for both hosts.
type Event struct {
	Provider string
	Delivery string
	Kind     string
	Remote   int64
	Private  bool
	Actor    string
	Branch   string
	Commits  []Commit
	Partial  bool
	Pull     *Pull
	Checks   *Checks
	Release  *Release
}

type login struct {
	Login string `json:"login"`
}

type run struct {
	Branch     string `json:"head_branch"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

type payload struct {
	Action     string `json:"action"`
	Ref        string `json:"ref"`
	Total      int    `json:"total_commits"`
	Repository struct {
		ID      int64 `json:"id"`
		Private bool  `json:"private"`
	} `json:"repository"`
	Sender  login `json:"sender"`
	Commits []struct {
		ID        string    `json:"id"`
		Message   string    `json:"message"`
		Timestamp time.Time `json:"timestamp"`
		Author    struct {
			Name string `json:"name"`
		} `json:"author"`
	} `json:"commits"`
	Pull *struct {
		Number int32  `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
		URL    string `json:"html_url"`
		State  string `json:"state"`
		Draft  bool   `json:"draft"`
		Merged bool   `json:"merged"`
		User   login  `json:"user"`
		Head   struct {
			Ref string `json:"ref"`
		} `json:"head"`
	} `json:"pull_request"`
	Suite   *run `json:"check_suite"`
	Run     *run `json:"workflow_run"`
	Release *struct {
		Name string `json:"name"`
		Tag  string `json:"tag_name"`
		URL  string `json:"html_url"`
	} `json:"release"`
}

// Verify compares the signature of the raw body before anything is parsed.
func Verify(provider string, h http.Header, body, secret []byte) error {
	sent := h.Get("X-Gitea-Signature")
	if provider == GitHub {
		sent = strings.TrimPrefix(h.Get("X-Hub-Signature-256"), "sha256=")
	}
	got, err := hex.DecodeString(sent)
	if err != nil || len(got) != sha256.Size || len(secret) == 0 {
		return ErrSignature
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	if !hmac.Equal(got, mac.Sum(nil)) {
		return ErrSignature
	}
	return nil
}

func Parse(provider string, h http.Header, body []byte) (Event, error) {
	e := Event{Provider: provider, Kind: h.Get("X-Gitea-Event"), Delivery: h.Get("X-Gitea-Delivery")}
	if provider == GitHub {
		e.Kind, e.Delivery = h.Get("X-GitHub-Event"), h.Get("X-GitHub-Delivery")
	}
	if e.Delivery == "" || len(e.Delivery) > 100 {
		return e, ErrIgnored
	}
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return e, err
	}
	e.Remote, e.Private, e.Actor = p.Repository.ID, p.Repository.Private, p.Sender.Login
	switch e.Kind {
	case "ping":
		return e, nil
	case "push":
		return e, p.push(&e)
	case "pull_request":
		return e, p.pull(&e)
	case "check_suite", "workflow_run":
		r := cmp.Or(p.Run, p.Suite)
		if r == nil {
			return e, ErrIgnored
		}
		e.Kind, e.Checks = "checks", &Checks{r.Branch, r.state()}
		return e, nil
	case "release":
		if p.Release == nil || p.Action != "published" {
			return e, ErrIgnored
		}
		e.Release = &Release{cmp.Or(p.Release.Name, p.Release.Tag), p.Release.URL}
		return e, nil
	}
	return e, ErrIgnored
}

func (p payload) push(e *Event) error {
	branch, ok := strings.CutPrefix(p.Ref, "refs/heads/")
	if !ok {
		return ErrIgnored
	}
	e.Branch = branch
	for _, c := range p.Commits {
		e.Commits = append(e.Commits, Commit{c.ID, c.Message, c.Author.Name, c.Timestamp})
	}
	e.Partial = p.Total > len(p.Commits) || len(p.Commits) >= 2048
	return nil
}

func (p payload) pull(e *Event) error {
	if p.Pull == nil {
		return ErrIgnored
	}
	e.Pull = &Pull{p.Pull.Number, p.Pull.Title, p.Pull.Body, p.Pull.URL, p.Pull.State, p.Pull.User.Login, p.Pull.Head.Ref}
	switch {
	case p.Pull.Merged:
		e.Pull.State = "merged"
	case p.Pull.State == "open" && p.Pull.Draft:
		e.Pull.State = "draft"
	}
	return nil
}

func (r run) state() string {
	switch {
	case r.Conclusion == "success", r.Conclusion == "neutral", r.Conclusion == "skipped":
		return "success"
	case r.Conclusion != "":
		return "failure"
	}
	return "pending"
}
