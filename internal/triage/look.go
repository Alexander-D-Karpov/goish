package triage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/githost"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/source"
)

const (
	firstMemory = 30
	readLines   = 250
	startLines  = 6
	maxMatches  = 40
	maxDiff     = 16 << 10
)

func itoa(n int) string { return strconv.Itoa(n) }

// box holds what one run may see; every request goes through the rights of its actor.
type box struct {
	catalog     bool
	repos       map[string]service.ChatRepository
	repoLookups int
	images      []string
	fetches     int
	links       []string
	searches    int
	t           *Triager
	actor       *service.Actor
	places      []service.AgentPlace
	code        map[string]*source.Code
	seen        []source.Fragment
	memory      map[string]uuid.UUID
	names       map[uuid.UUID]string
	issues      map[string]bool
	closed      map[string]bool
	hidden      []string
}

func (t *Triager) open(a *service.Actor, places []service.AgentPlace) *box {
	return &box{t: t, actor: a, places: places, code: map[string]*source.Code{}, memory: map[string]uuid.UUID{}, names: map[uuid.UUID]string{}, issues: map[string]bool{}, closed: map[string]bool{}}
}

func (b *box) withCode() []string {
	var out []string
	for _, p := range b.places {
		if p.Repository != nil {
			out = append(out, p.Key)
		}
	}
	return out
}

func (b *box) tools() []string {
	out := []string{"recall", "find_issues", "read_issue"}
	if b.catalog {
		out = append(out, "find_repositories")
	}
	if len(b.t.WebHosts) > 0 {
		out = append(out, "web_fetch")
	}
	if b.t.Search != nil {
		out = append(out, "web_search")
	}
	if len(b.withCode()) > 0 {
		out = append(out, "list_files", "search_code", "read_file", "commits", "read_commit")
	}
	return out
}

func (b *box) place(key string) (service.AgentPlace, error) {
	if key == "" && len(b.places) == 1 {
		return b.places[0], nil
	}
	n := slices.IndexFunc(b.places, func(p service.AgentPlace) bool { return strings.EqualFold(p.Key, key) })
	if n < 0 {
		return service.AgentPlace{}, errors.New("this project is not open for the task")
	}
	return b.places[n], nil
}

// repository opens the code of a project once per run, so all lines come from the same revision.
func (b *box) repository(ctx context.Context, p service.AgentPlace) (*source.Code, githost.Repo, error) {
	if p.Repository == nil {
		return nil, githost.Repo{}, errors.New("the code of this project is not open")
	}
	r := githost.Repo{Provider: p.Repository.Provider, Owner: p.Repository.Owner, Name: p.Repository.Name}
	if c := b.code[p.Key]; c != nil {
		return c, r, nil
	}
	c, err := b.t.src.Open(ctx, r, p.Repository.Branch, p.Folders)
	if err != nil {
		b.t.log.WarnContext(ctx, "repository is not readable", "provider", r.Provider, "error", err)
		return nil, r, errors.New("the repository is not available now")
	}
	b.code[p.Key] = c
	return c, r, nil
}

func (l look) target() string {
	switch l.Tool {
	case "read_file":
		if l.From > 0 {
			return fmt.Sprintf("%s:%d-%d", l.Path, l.From, max(l.To, l.From))
		}
		return l.Path
	case "list_files":
		return strings.Trim(l.Path, "/") + "/"
	case "commits":
		return l.Path
	}
	return l.Query
}

// look answers one request and shows it to people; a failure is an answer too.
func (b *box) look(ctx context.Context, run *service.Run, l look) finding {
	out := finding{Look: l}
	if l.Tool == "find_repositories" {
		if !b.catalog || b.repoLookups >= 5 || domain.HasSecret(l.Query) {
			out.Error = "repository search not available"
			return out
		}
		b.repoLookups++
		step, e := run.Step(ctx, l.Tool, "", true)
		if e != nil {
			out.Error = "lookup unavailable"
			return out
		}
		hits, e := b.t.svc.FindRepositories(ctx, b.actor, l.Project, l.Query)
		if e != nil {
			out.Error = "cannot read repository, check spelling and application access"
		} else {
			out.Result = hits
			if len(hits) == 1 {
				b.repos[strings.ToLower(hits[0].URL)] = hits[0]
			}
		}
		if err := step.End(ctx, "", len(hits), e == nil); err != nil {
			b.t.log.WarnContext(ctx, "catalog step failed", "error", err)
		}
		return out
	}
	if l.Tool == "web_fetch" {
		return b.fetchPage(ctx, run, l)
	}
	if l.Tool == "web_search" {
		return b.search(ctx, run, l)
	}
	p, err := b.place(l.Project)
	private := err == nil && p.Repository != nil && p.Repository.Private && slices.Contains([]string{"list_files", "search_code", "read_file", "commits", "read_commit"}, l.Tool)
	target := l.target()
	if domain.HasSecret(target) {
		target = ""
	}
	show, bad := run.Step(ctx, l.Tool, target, private)
	if bad != nil {
		out.Error = "the request failed"
		return out
	}
	found := 0
	if err == nil {
		out.Result, found, err = b.fetch(ctx, p, l)
		if private || !p.Public {
			raw, _ := json.Marshal(out.Result)
			b.hidden = append(b.hidden, string(raw))
		}
	}
	if err != nil {
		out.Result, out.Error = nil, err.Error()
	}
	if end := show.End(ctx, "", found, err == nil); end != nil {
		b.t.log.WarnContext(ctx, "step is not saved", "error", end)
	}
	return out
}

func (b *box) fetch(ctx context.Context, p service.AgentPlace, l look) (any, int, error) {
	switch l.Tool {
	case "recall":
		m, err := b.recall(ctx, []service.AgentPlace{p}, l.Query, 15)
		return m, len(m), err
	case "find_issues":
		m, err := b.similar(ctx, []service.AgentPlace{p}, l.Query, 12)
		return m, len(m), err
	case "read_issue":
		v, err := b.issue(ctx, l.Query)
		return v, 1, err
	}
	code, repo, err := b.repository(ctx, p)
	if err != nil {
		return nil, 0, err
	}
	switch l.Tool {
	case "list_files":
		v := code.List(l.Path, 200)
		return v, len(v), nil
	case "search_code":
		if len(strings.TrimSpace(l.Query)) < 2 {
			return nil, 0, errors.New("the query is too short")
		}
		v := code.Search(l.Query, l.Path, maxMatches)
		return v, len(v), nil
	case "read_file":
		f, ok := code.Read(l.Path, l.From, l.To, readLines)
		if !ok {
			return nil, 0, fmt.Errorf("no such file, similar names: %s", strings.Join(code.Similar(l.Path, 8), ", "))
		}
		b.seen = append(b.seen, f)
		return f, f.End - f.Start + 1, nil
	case "commits":
		list, err := b.t.src.Git().Commits(ctx, repo, code.SHA, strings.Trim(l.Path, "/"), 20)
		if err != nil {
			return nil, 0, errors.New("the history is not available now")
		}
		out := []map[string]string{}
		for _, c := range list {
			out = append(out, map[string]string{"sha": c.SHA, "author": c.Author, "date": c.Time.Format("2006-01-02"), "message": domain.Shorten(c.Message, 400)})
		}
		return out, len(out), nil
	case "read_commit":
		if !hash(l.Query) {
			return nil, 0, errors.New("send the hash of a commit")
		}
		d, err := b.t.src.Git().Diff(ctx, repo, l.Query)
		if err != nil {
			return nil, 0, errors.New("no such commit")
		}
		d = code.Patch(d, maxDiff)
		return d, strings.Count(d, "diff --git "), nil
	}
	return nil, 0, errors.New("unknown tool")
}

func hash(s string) bool {
	return len(s) >= 7 && len(s) <= 64 && strings.Trim(strings.ToLower(s), "0123456789abcdef") == ""
}

type entry struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Body    string `json:"body,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Issue   string `json:"issue,omitempty"`
	Date    string `json:"date"`
}

func (b *box) entries(list []service.Memory) []entry {
	out := []entry{}
	for _, m := range list {
		name := b.names[m.ID]
		if name == "" {
			name = fmt.Sprintf("m%d", len(b.names)+1)
			b.names[m.ID], b.memory[name], b.closed[m.ID.String()] = name, m.ID, !m.Open
			if !m.Open {
				b.hidden = append(b.hidden, m.Title, m.Body, m.Reason)
			}
		}
		out = append(out, entry{name, m.Project, m.Kind, m.Title, m.Body, m.Reason, m.Issue, m.DecidedAt.Format("2006-01-02")})
	}
	return out
}

func (b *box) recall(ctx context.Context, places []service.AgentPlace, text string, limit int) ([]entry, error) {
	list, err := b.t.svc.Recall(ctx, b.actor, places, text, limit)
	return b.entries(list), err
}

func (b *box) similar(ctx context.Context, places []service.AgentPlace, text string, limit int) ([]candidate, error) {
	list, err := b.t.svc.Similar(ctx, b.actor, places, text, limit)
	return b.offer(list), err
}

type candidate struct {
	Key        string  `json:"key"`
	Title      string  `json:"title"`
	Type       string  `json:"type"`
	Status     string  `json:"status"`
	Closed     bool    `json:"closed"`
	Resolution *string `json:"resolution,omitempty"`
	Note       string  `json:"resolution_note,omitempty"`
	Minutes    *int32  `json:"estimate_minutes,omitempty"`
	Text       string  `json:"text"`
}

// offer remembers keys that the server itself has shown; links to anything else are dropped.
func (b *box) offer(list []service.Candidate) []candidate {
	out := []candidate{}
	for _, c := range list {
		b.issues[c.Key()] = true
		if p, err := b.place(c.Project); err != nil || !p.Public {
			b.hidden = append(b.hidden, c.Title, c.Body)
		}
		out = append(out, candidate{c.Key(), c.Title, c.Type, c.Status, c.ClosedAt != nil, c.Resolution, c.Note, c.EstLikely, domain.Shorten(c.Body, 700)})
	}
	return out
}

func (b *box) issue(ctx context.Context, ref string) (any, error) {
	missing := errors.New("no such issue in the projects of this task")
	r, ok := domain.ParseRef(strings.TrimSpace(ref), "")
	if !ok || r.Project == "" {
		return nil, missing
	}
	if _, err := b.place(r.Project); err != nil {
		return nil, missing
	}
	d, err := b.t.svc.Issue(ctx, b.actor, r.String())
	if err != nil {
		return nil, missing
	}
	comments, err := b.t.svc.Discussion(ctx, b.actor, r.String(), 15)
	if err != nil {
		return nil, missing
	}
	b.issues[d.Key()] = true
	out := map[string]any{"key": d.Key(), "title": d.Title, "type": d.Type, "status": d.Status, "priority": d.Priority, "closed": d.ClosedAt != nil, "text": domain.Shorten(d.Body, 12000), "comments": comments}
	if d.ResolutionNote != "" {
		out["result"] = domain.Shorten(d.ResolutionNote, 2000)
	}
	links, commits, checks := []string{}, []string{}, []string{}
	for _, l := range d.Links {
		links = append(links, l.Relation+" "+l.Key+" "+l.Title)
	}
	for _, c := range d.Commits {
		commits = append(commits, c.SHA+" "+c.Title)
	}
	for _, c := range d.Checklist {
		checks = append(checks, c.Text)
	}
	out["links"], out["commits"], out["checklist"] = links, commits, checks
	return out, nil
}

// contains accepts evidence only for lines that the agent has read.
func (b *box) contains(e domain.Evidence) bool {
	return e.Start > 0 && e.Start <= e.End && slices.ContainsFunc(b.seen, func(f source.Fragment) bool { return f.Path == e.Path && e.Start >= f.Start && e.End <= f.End })
}

// begin gives a head start: files that share words with the report, chosen without the agent.
func (b *box) begin(ctx context.Context, text string) (string, []source.Fragment) {
	if len(b.places) != 1 || b.places[0].Repository == nil {
		return "", nil
	}
	c, _, err := b.repository(ctx, b.places[0])
	if err != nil {
		b.places[0].Repository = nil
		return "", nil
	}
	b.seen = append(b.seen, c.Best(words(text), startLines)...)
	return c.SHA, b.seen
}

// words keeps identifiers and latin terms, because code rarely contains the language of a report.
func words(text string) []string {
	var out []string
	add := func(w string) {
		if w = strings.ToLower(w); len(w) >= 4 && !slices.Contains(out, w) && len(out) < 60 {
			out = append(out, w)
		}
	}
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !(r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_')) }) {
		add(w)
		part := ""
		for _, r := range w {
			if unicode.IsUpper(r) || r == '_' {
				add(part)
				part = ""
			}
			part += string(r)
		}
		add(part)
	}
	return out
}

const phrase = 6

// repeats finds a run of words from something closed in a text that everyone would read.
func (b *box) repeats(text string) bool {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) < phrase {
		return false
	}
	known := map[string]bool{}
	for _, h := range b.hidden {
		w := strings.FieldsFunc(strings.ToLower(h), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		for n := 0; n+phrase <= len(w); n++ {
			known[strings.Join(w[n:n+phrase], " ")] = true
		}
	}
	for n := 0; n+phrase <= len(words); n++ {
		if known[strings.Join(words[n:n+phrase], " ")] {
			return true
		}
	}
	return false
}

func (b *box) privateQuery(q string) bool {
	if b.repeats(q) {
		return true
	}
	terms := " " + strings.ToLower(q) + " "
	for _, p := range b.places {
		if p.Public {
			continue
		}
		for _, name := range []string{p.Name, p.Key} {
			if name != "" && strings.Contains(terms, " "+strings.ToLower(name)+" ") {
				return true
			}
		}
	}
	return false
}
func (b *box) search(ctx context.Context, run *service.Run, l look) finding {
	f := finding{Look: l}
	q := strings.Join(strings.Fields(l.Query), " ")
	if b.t.Search == nil || b.searches >= 3 || !codex.SearchQuery(l.Query) || b.privateQuery(q) {
		f.Error = "Use only short public technical keywords. Maximum three searches."
		return f
	}
	b.searches++
	step, err := run.Step(ctx, "web_search", q, false)
	if err != nil {
		f.Error = "search unavailable"
		return f
	}
	hits, err := b.t.Search(ctx, q)
	var urls []string
	for _, hit := range hits {
		b.links = append(b.links, hit.URL)
		urls = append(urls, hit.URL)
	}
	if err != nil || len(hits) == 0 {
		f.Error = "Search unavailable. Do not claim verification."
	} else {
		f.Result = hits
	}
	if err := step.End(ctx, strings.Join(urls, "\n"), len(hits), f.Error == ""); err != nil {
		b.t.log.WarnContext(ctx, "search step is not saved", "error", err)
	}
	return f
}
