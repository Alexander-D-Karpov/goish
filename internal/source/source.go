// Package source keeps readable snapshots of repositories in memory, so the agent can walk through code without a checkout.
package source

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/githost"
)

const (
	maxFile     = 200 << 10
	maxText     = 32 << 20
	maxUnpacked = 512 << 20
	keep        = 3
	fresh       = time.Minute
	window      = 60
)

var known = map[string]bool{".go": true, ".mod": true, ".py": true, ".js": true, ".mjs": true, ".ts": true, ".tsx": true, ".jsx": true, ".svelte": true, ".vue": true, ".rs": true, ".c": true, ".h": true, ".cpp": true, ".hpp": true, ".cc": true,
	".java": true, ".kt": true, ".cs": true, ".rb": true, ".php": true, ".swift": true, ".sql": true, ".lua": true, ".zig": true, ".html": true, ".css": true, ".scss": true, ".md": true, ".glsl": true, ".proto": true, ".sh": true,
	".toml": true, ".yaml": true, ".yml": true, ".json": true, ".tf": true, ".txt": true}

var named = []string{"dockerfile", "makefile", "caddyfile", "justfile"}

var closed = []string{"secret", "credential", "password", "passwd", ".env", "id_rsa", ".pem", ".key", "token", "vendor/", "node_modules/", "third_party/", "dist/", "build/", ".min.", ".git/", "testdata/", ".gen.", "package-lock.json", "go.sum"}

// Readable leaves out secrets, dependencies and build results whatever the policy says.
func Readable(p string, dirs []string) bool {
	low := strings.ToLower(p)
	if !known[path.Ext(low)] && !slices.Contains(named, path.Base(low)) {
		return false
	}
	if slices.ContainsFunc(closed, func(c string) bool {
		return strings.Contains("/"+low, "/"+c) || (!strings.HasSuffix(c, "/") && strings.Contains(low, c))
	}) {
		return false
	}
	return inside(p, dirs)
}

func inside(p string, dirs []string) bool {
	return len(dirs) == 0 || slices.ContainsFunc(dirs, func(d string) bool {
		d = strings.Trim(d, "/")
		return p == d || strings.HasPrefix(p, d+"/")
	})
}

// Fragment is a piece of a file at a fixed revision; evidence may point only inside it.
type Fragment struct {
	Path  string `json:"path"`
	Start int    `json:"start_line"`
	End   int    `json:"end_line"`
	Text  string `json:"text"`
}

// Code is one revision of one repository, limited to the folders that the project opened.
type Code struct {
	SHA  string
	Cut  bool
	dirs []string
	snap *snapshot
}

type snapshot struct {
	files map[string][]string
	names []string
	cut   bool
}

type entry struct {
	once sync.Once
	snap *snapshot
	err  error
	used time.Time
}

type head struct {
	sha string
	at  time.Time
}

type Library struct {
	git   *githost.Client
	mu    sync.Mutex
	snaps map[string]*entry
	heads map[string]head
}

func New(git *githost.Client) *Library {
	return &Library{git: git, snaps: map[string]*entry{}, heads: map[string]head{}}
}

func (l *Library) Git() *githost.Client { return l.git }

// Open loads the newest revision of a branch; an empty name means the default branch.
func (l *Library) Open(ctx context.Context, r githost.Repo, branch string, dirs []string) (*Code, error) {
	sha, err := l.head(ctx, r, branch)
	if err != nil {
		return nil, err
	}
	id := r.Provider + "/" + r.Owner + "/" + r.Name + "@" + sha
	e := l.entry(id)
	e.once.Do(func() { e.snap, e.err = l.load(ctx, r, sha) })
	if e.err != nil {
		l.mu.Lock()
		delete(l.snaps, id)
		l.mu.Unlock()
		return nil, e.err
	}
	return &Code{sha, e.snap.cut, dirs, e.snap}, nil
}

func (l *Library) head(ctx context.Context, r githost.Repo, branch string) (string, error) {
	id := r.Provider + "/" + r.Owner + "/" + r.Name + "#" + branch
	l.mu.Lock()
	h := l.heads[id]
	l.mu.Unlock()
	if time.Since(h.at) < fresh {
		return h.sha, nil
	}
	if branch == "" {
		info, err := l.git.Info(ctx, r)
		if err != nil {
			return "", err
		}
		branch = info.Branch
	}
	sha, err := l.git.Head(ctx, r, branch)
	if err != nil {
		return "", err
	}
	l.mu.Lock()
	l.heads[id] = head{sha, time.Now()}
	l.mu.Unlock()
	return sha, nil
}

func (l *Library) entry(id string) *entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.snaps[id]
	if e == nil {
		if len(l.snaps) >= keep {
			oldest := ""
			for k, v := range l.snaps {
				if oldest == "" || v.used.Before(l.snaps[oldest].used) {
					oldest = k
				}
			}
			delete(l.snaps, oldest)
		}
		e = &entry{}
		l.snaps[id] = e
	}
	e.used = time.Now()
	return e
}

func (l *Library) load(ctx context.Context, r githost.Repo, sha string) (*snapshot, error) {
	body, err := l.git.Archive(ctx, r, sha)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return unpack(body)
}

// unpack keeps small text files only and never writes anything to the disk.
func unpack(body io.Reader) (*snapshot, error) {
	z, err := gzip.NewReader(body)
	if err != nil {
		return nil, err
	}
	s := &snapshot{files: map[string][]string{}}
	t, total := tar.NewReader(io.LimitReader(z, maxUnpacked)), 0
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if len(s.files) > 0 {
				s.cut = true
				break
			}
			return nil, err
		}
		_, name, ok := strings.Cut(path.Clean(h.Name), "/")
		if h.Typeflag != tar.TypeReg || !ok || h.Size > maxFile || !Readable(name, nil) {
			continue
		}
		if total += int(h.Size); total > maxText {
			s.cut = true
			break
		}
		b, err := io.ReadAll(t)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
			continue
		}
		s.files[name] = visible(name, string(b))
		s.names = append(s.names, name)
	}
	slices.Sort(s.names)
	return s, nil
}

var settings = []string{".yaml", ".yml", ".toml", ".json", ".tf", ".txt"}

// visible hides lines that hold keys, a config in the repository may contain a live one.
func visible(name, body string) []string {
	hidden := domain.SecretLine
	if slices.Contains(settings, strings.ToLower(path.Ext(name))) {
		hidden = domain.HasSecret
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(body, "\r\n", "\n"), "\n"), "\n")
	for n, l := range lines {
		if hidden(l) {
			lines[n] = "[hidden: looks like a secret]"
		}
	}
	return lines
}

func (c *Code) names() []string {
	if len(c.dirs) == 0 {
		return c.snap.names
	}
	return slices.DeleteFunc(slices.Clone(c.snap.names), func(n string) bool { return !inside(n, c.dirs) })
}

// List shows what lies directly in a folder; folders end with a slash.
func (c *Code) List(dir string, limit int) []string {
	dir = strings.Trim(path.Clean("/"+dir), "/")
	if dir != "" {
		dir += "/"
	}
	out := []string{}
	for _, n := range c.names() {
		rest, ok := strings.CutPrefix(n, dir)
		if !ok {
			continue
		}
		if sub, _, deep := strings.Cut(rest, "/"); deep {
			rest = sub + "/"
		}
		if !slices.Contains(out, dir+rest) && len(out) < limit {
			out = append(out, dir+rest)
		}
	}
	return out
}

type Match struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Search takes a regular expression, or plain text when the expression is broken, and ignores case.
func (c *Code) Search(query, dir string, limit int) []Match {
	re, err := regexp.Compile("(?i)" + query)
	if err != nil {
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	}
	dir = strings.Trim(path.Clean("/"+dir), "/")
	out := []Match{}
	for _, n := range c.names() {
		if dir != "" && !inside(n, []string{dir}) {
			continue
		}
		inFile := 0
		for i, l := range c.snap.files[n] {
			if !re.MatchString(l) {
				continue
			}
			if inFile++; inFile > 8 {
				break
			}
			if out = append(out, Match{n, i + 1, clip(strings.TrimSpace(l), 240)}); len(out) >= limit {
				return out
			}
		}
	}
	return out
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Read returns lines from..to of a file, or nothing when the file is closed or missing.
func (c *Code) Read(name string, from, to, limit int) (Fragment, bool) {
	name = strings.Trim(path.Clean("/"+name), "/")
	lines, ok := c.snap.files[name]
	if !ok || !inside(name, c.dirs) {
		return Fragment{}, false
	}
	from = min(max(from, 1), len(lines))
	if to < from {
		to = from + limit - 1
	}
	to = min(to, len(lines), from+limit-1)
	return Fragment{name, from, to, strings.Join(lines[from-1:to], "\n")}, true
}

// Similar names help when the agent guessed a path almost right.
func (c *Code) Similar(name string, limit int) []string {
	base, out := strings.ToLower(path.Base(name)), []string{}
	for _, n := range c.names() {
		if strings.Contains(strings.ToLower(n), base) && len(out) < limit {
			out = append(out, n)
		}
	}
	return out
}

// Best returns the windows that share the most words with a text, a head start for the agent.
func (c *Code) Best(words []string, limit int) []Fragment {
	type scored struct {
		name  string
		from  int
		score int
	}
	var all []scored
	for _, n := range c.names() {
		low, lines := strings.ToLower(n), c.snap.files[n]
		inPath := 0
		for _, w := range words {
			if strings.Contains(low, w) {
				inPath += 3
			}
		}
		top := scored{name: n}
		for from := 0; from < len(lines); from += window / 2 {
			seen := map[string]bool{}
			for _, l := range lines[from:min(from+window, len(lines))] {
				l = strings.ToLower(l)
				for _, w := range words {
					if !seen[w] && strings.Contains(l, w) {
						seen[w] = true
					}
				}
			}
			if len(seen) > top.score {
				top.from, top.score = from, len(seen)
			}
		}
		if top.score += inPath; top.score > 0 {
			all = append(all, top)
		}
	}
	slices.SortStableFunc(all, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	out := []Fragment{}
	for _, s := range all[:min(len(all), limit)] {
		if f, ok := c.Read(s.name, s.from+1, 0, window); ok {
			out = append(out, f)
		}
	}
	return out
}

// Patch drops files of a diff that the project keeps closed.
func (c *Code) Patch(diff string, limit int) string {
	var b strings.Builder
	for n, part := range strings.Split("\n"+diff, "\ndiff --git ") {
		if n == 0 {
			continue
		}
		header, _, _ := strings.Cut(part, "\n")
		_, name, ok := strings.Cut(header, " b/")
		if !ok || !Readable(name, c.dirs) {
			continue
		}
		b.WriteString("diff --git " + strings.Join(visible(name, part), "\n") + "\n")
	}
	return clip(b.String(), limit)
}
