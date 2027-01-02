package web

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/i18n"
	"go.akarpov.ru/goish/internal/markdown"
	"go.akarpov.ru/goish/internal/service"
)

var (
	typeNames     = map[string]string{"task": "Task", "bug": "Bug", "feature": "Feature", "improvement": "Improvement", "epic": "Epic", "story": "Story", "subtask": "Subtask"}
	groupNames    = map[string]string{"backlog": "Backlog", "todo": "To do", "in_progress": "In progress", "review": "Review", "testing": "Testing", "done": "Done"}
	priorityNames = map[string]string{"urgent": "Urgent", "high": "High", "normal": "Normal", "low": "Low", "none": "No priority"}
	priorityCodes = map[string]string{"urgent": "p0", "high": "p1", "normal": "p2", "low": "p3", "none": "none"}
	severityNames = map[string]string{"minor": "Minor", "major": "Major", "critical": "Critical", "blocker": "Blocker"}
	resultNames   = map[string]string{"completed": "Done", "fixed": "Fixed", "duplicate": "Duplicate", "declined": "Declined", "cannot_reproduce": "Cannot reproduce"}
	roleNames     = map[string]string{"owner": "Owner", "maintainer": "Maintainer", "member": "Member", "reporter": "Reporter", "guest": "Reader"}
	confidence    = map[string]string{"low": "Low confidence", "medium": "Medium confidence", "high": "High confidence"}
	stateNames    = map[string]string{"queued": "Analyzing", "running": "Analyzing", "ready": "Ready", "needs_review": "Check it", "retry_wait": "Waiting to retry", "paused": "Codex is paused", "failed": "Analysis failed", "skipped": "Not analyzed", "needs_approval": "Needs permission"}
	kindNames     = map[string]string{"decision": "Decision", "constraint": "Constraint", "convention": "Convention", "fact": "Fact"}
	toolIcons     = map[string]string{"find_repositories": "git", "web_fetch": "globe", "web_search": "globe", "recall": "idea", "find_issues": "search", "read_issue": "tasks", "list_files": "list", "search_code": "search", "read_file": "eye", "commits": "git", "read_commit": "git"}
	toolFounds    = map[string]string{"recall": "%d entry|%d entries", "find_issues": "%d issue|%d issues", "list_files": "%d file|%d files", "search_code": "%d line|%d lines", "read_file": "%d line|%d lines", "commits": "%d commit|%d commits", "read_commit": "%d file|%d files"}
	ideaNames     = map[string]string{"new": "New", "considering": "Considering", "later": "Later", "done": "Done", "archived": "Archive"}
	releaseNames  = map[string]string{"planned": "Planned", "active": "In progress", "released": "Released", "cancelled": "Cancelled"}
	sourceNames   = map[string]string{"github": "GitHub", "gitea": "Gitea"}
	relationNames = map[string]string{"related": "Related", "blocks": "Blocks", "blocked_by": "Blocked by", "duplicate": "Looks like a duplicate", "regression": "May be a regression", "mentioned": "Mentioned in"}
	noticeNames   = map[string]string{"assigned": "Someone assigns me", "mention": "Someone mentions me", "comment": "Comments on issues I follow", "status": "Status changes", "question": "The team asks about my report", "reply": "An author answers a question", "report": "New reports in my projects", "decision": "Decisions on my reports", "due": "Due date is close or missed", "reminder": "Time to return to an idea", "unblocked": "A blocker of my issue closes", "agent": "My agent creates an issue or hands it over for testing"}
	scopeNames    = map[string]string{"projects:read": "Read projects and columns", "projects:write": "Change project settings", "projects:create": "Create projects after your confirmation", "issues:read": "Read issues and comments", "issues:write": "Create and edit issues", "issues:move": "Move and close issues", "issues:claim": "Take the next free issue", "issues:priority": "Set priority", "issues:estimate": "Set estimates", "issues:batch": "Change many issues after your confirmation", "comments:write": "Comment", "reports:write": "Send reports", "triage:read": "Read the inbox", "triage:write": "Decide on reports", "releases:write": "Manage releases", "analysis:read": "Read Codex results", "analysis:run": "Start Codex analysis", "memory:read": "Read decisions of projects", "memory:write": "Write decisions of projects", "plan:read": "Read my plan and notifications", "plan:write": "Change my plan", "ideas:read": "Read my private ideas", "ideas:write": "Write my private ideas", "ideas:convert": "Turn ideas into issues after your confirmation"}
)

func pick(names map[string]string) func(string) string {
	return func(v string) string {
		if n := names[v]; n != "" {
			return n
		}
		return v
	}
}

func dict(pairs ...any) (map[string]any, error) {
	if len(pairs)%2 != 0 {
		return nil, errors.New("dict needs pairs")
	}
	m := make(map[string]any, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		k, ok := pairs[i].(string)
		if !ok {
			return nil, errors.New("dict needs string keys")
		}
		m[k] = pairs[i+1]
	}
	return m, nil
}

// functions binds every helper to one language, so templates never pass it around.
func functions(lang string, assets *Assets, now func() time.Time) template.FuncMap {
	t := func(key any, args ...any) string { return i18n.T(lang, fmt.Sprint(key), args...) }
	named := func(m map[string]string) func(any) string {
		get := pick(m)
		return func(v any) string { return t(get(text(v))) }
	}
	return template.FuncMap{
		"skillCommand": func(dir, base string) string {
			return fmt.Sprintf("dir=\"$HOME/%s/skills/goish\" && mkdir -p \"$dir\" && curl -fsS '%s/docs/agents/goish/SKILL.md' -o \"$dir/SKILL.md.tmp\" && mv \"$dir/SKILL.md.tmp\" \"$dir/SKILL.md\"", dir, base)
		},
		"t": t, "lang": func() string { return lang },
		"n":           func(key string, n any) string { return i18n.N(lang, key, number(n)) },
		"kindName":    named(kindNames),
		"sourceLinks": strings.Fields,
		"toolIcon":    func(tool string) string { return toolIcons[tool] },
		"toolFound": func(s service.StepView, lang string) string {
			if s.Tool == "web_fetch" && s.Found > 0 {
				return fmt.Sprintf("HTTP %d", s.Found)
			}
			if f := toolFounds[s.Tool]; f != "" {
				return i18n.N(lang, f, int(s.Found))
			}
			return ""
		},
		"month":    func(at time.Time) string { return i18n.Month(lang, at) },
		"dayOf":    func(at time.Time) string { return at.Format("02.01") },
		"unix":     func(at time.Time) int64 { return at.Unix() },
		"ago":      func(at any) string { return i18n.Ago(lang, moment(at), now()) },
		"day":      func(at any) string { return i18n.Date(lang, moment(at), now()) },
		"iso":      func(at any) string { return moment(at).UTC().Format(time.RFC3339) },
		"due":      func(s string) string { return dueText(lang, s, now()) },
		"mins":     func(m int32) string { return i18n.Minutes(lang, m) },
		"mins64":   func(m int64) string { return i18n.Minutes(lang, int32(min(m, 1<<30))) },
		"work":     func(m int64) string { return i18n.Hours(lang, m) },
		"est":      func(e *domain.Estimate) string { return estimate(lang, e) },
		"hours":    func(m int32) string { return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(m)/60), ".0") },
		"typeName": named(typeNames), "groupName": named(groupNames), "prioName": named(priorityNames), "sevName": named(severityNames), "resultName": named(resultNames), "roleName": named(roleNames),
		"confidence": named(confidence), "stateName": named(stateNames), "ideaName": named(ideaNames), "releaseName": named(releaseNames), "hostName": named(sourceNames), "relName": named(relationNames),
		"noticeName": named(noticeNames), "scopeName": named(scopeNames), "ruleName": named(moderationNames),
		"prioCode": func(p string) string { return priorityCodes[p] },
		"P":        func(p string) string { return strings.ToUpper(priorityCodes[p]) },
		"asset":    assets.URL, "imports": func() template.HTML { return template.HTML(assets.imports) },
		"dict": dict, "list": func(v ...any) []any { return v }, "strings": func(v ...string) []string { return v },
		"has":     func(l []string, v string) bool { return slices.Contains(l, v) },
		"join":    strings.Join,
		"grouped": grouped,
		"usagePercent": func(used, budget int64) string {
			if budget <= 0 {
				return "—"
			}
			ratio := 100 * float64(used) / float64(budget)
			v := strings.TrimRight(strings.TrimRight(strconv.FormatFloat(ratio, 'f', 2, 64), "0"), ".")
			if used > 0 && v == "0" {
				v = "<0.01"
			}
			if lang == "ru" {
				v = strings.Replace(v, ".", ",", 1)
			}
			return v + "%"
		},
		"shortDate": func(day string) string {
			dt, err := time.Parse(time.DateOnly, day)
			if err != nil || lang != "ru" {
				return day
			}
			return dt.Format("02.01.2006")
		},
		"windowLabel": func(m int64) string {
			switch {
			case m <= 0:
				return t("Current window")
			case m%1440 == 0:
				return i18n.N(lang, "%d day|%d days", int(m/1440))
			case m%60 == 0:
				return t("%d hours", m/60)
			default:
				return t("%d minutes", m)
			}
		},
		"lower":   strings.ToLower,
		"initial": initial,
		"text":    text,
		"uuid":    func() string { return uuid.NewString() },
		"json": func(v any) (string, error) {
			b, err := json.Marshal(v)
			return string(b), err
		},
		"add":     func(a, b int) int { return a + b },
		"pct":     func(a, b any) int { return percent(number(a), number(b)) },
		"short":   domain.Shorten,
		"query":   withQuery,
		"notice":  func(n service.Notice) string { return noticeText(lang, n) },
		"size":    func(n int64) string { return size(lang, n) },
		"excerpt": func(s string) string { return markdown.Excerpt(s, 160) },
		"same":    func(p *Project, key string) bool { return p != nil && p.Key == key },
		"sameKey": func(p *service.ProjectView, key string) bool { return p != nil && p.Key == key },
		"pickView": func(personal bool) string {
			if personal {
				return "me"
			}
			return "project"
		},
		"next":  func(u, cursor string) string { return withQuery(u, "cursor", cursor) },
		"opts":  options,
		"level": level,
		"linkIcon": func(relation string) string {
			if strings.HasPrefix(relation, "block") {
				return "block"
			}
			return "link"
		},
		"num":         number,
		"deeper":      func(n int32, by int) int { return int(n) + by },
		"treeDepth":   treeDepth,
		"settingsTab": func(path string) string { return cmp.Or(strings.TrimPrefix(path, "/"), "profile") },
		"past":        func(t time.Time) bool { return t.Before(now()) },
		"pickText": func(ok bool, yes, no string) string {
			if ok {
				return yes
			}
			return no
		},
		"scopesOf": func(t *service.TokenView, project string) []string {
			if t == nil {
				return nil
			}
			if project != "" && t.ProjectScopes[project] != nil {
				return t.ProjectScopes[project]
			}
			return t.Scopes
		},
		"param":  param,
		"column": columnID,
		"on":     section,
		"loose":  func(o map[string]any, name string) any { return o[name] },
		"pairs":  pairs,
		"cut":    func(s string, n int) string { return s[:min(n, len(s))] },
		"marks":  marks,
		"kinds":  func() []string { return service.NoticeKinds },
		"scopes": func() []string { return service.AllScopes },
		"hues":   func() []string { return domain.Hues },
		"groups": func() []string { return domain.Groups },
		"types":  func() []string { return domain.Types },
		"prios":  func() []string { return domain.Priorities },
		"sevs":   func() []string { return domain.Severities },
	}
}

var moderationNames = map[string]string{"trap": "A hidden field was filled in", "repeated": "The same text was sent again", "copied": "Other accounts sent the same text", "links": "Too many links"}

func grouped(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "\u202f" + s[i:]
	}
	return s
}

func text(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case *string:
		if v == nil {
			return ""
		}
		return *v
	}
	return fmt.Sprint(v)
}

func number(v any) int {
	switch v := v.(type) {
	case int:
		return v
	case int32:
		return int(v)
	case int64:
		return int(v)
	case *int32:
		if v != nil {
			return int(*v)
		}
	case *int64:
		if v != nil {
			return int(*v)
		}
	}
	return 0
}

func percent(a, b int) int {
	if b == 0 {
		return 0
	}
	return a * 100 / b
}

func moment(v any) time.Time {
	switch v := v.(type) {
	case time.Time:
		return v
	case *time.Time:
		if v != nil {
			return *v
		}
	case string:
		t, _ := time.Parse(time.RFC3339, v)
		return t
	}
	return time.Time{}
}

func dueText(lang, s string, now time.Time) string {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return ""
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	switch d.Sub(today).Hours() / 24 {
	case 0:
		return i18n.T(lang, "Today")
	case 1:
		return i18n.T(lang, "Tomorrow")
	case -1:
		return i18n.T(lang, "Yesterday")
	}
	return i18n.Date(lang, d, now)
}

func estimate(lang string, e *domain.Estimate) string {
	if e == nil {
		return ""
	}
	return i18n.Range(lang, e.Min, e.Max)
}

func initial(s string) string {
	for _, r := range s {
		return strings.ToUpper(string(r))
	}
	return "?"
}

// marks turns search highlights into safe markup.
func marks(s string) template.HTML {
	s = template.HTMLEscapeString(s)
	return template.HTML(strings.NewReplacer("\x02", "<mark>", "\x03", "</mark>").Replace(s))
}

type option struct{ V, N string }

// options keeps the order of choices, unlike a map.
func options(pairs ...string) []option {
	out := make([]option, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, option{pairs[i], pairs[i+1]})
	}
	return out
}

var noticeTexts = map[string]string{
	"assigned": "%s changed the assignee", "mention": "%s mentioned you", "comment": "%s commented", "status": "%s changed the status", "question": "%s asks you for details", "reply": "%s answered your question",
	"report": "%s sent a report", "decision": "%s decided on your report", "agent": "%s updated the issue", "transfer": "%s offers you to own the project",
}

// treeDepth counts parents of a line in a plan that is not saved yet.
func treeDepth(items []service.TreeNode, ref string) int {
	parents := map[string]string{}
	for _, n := range items {
		parents[n.Ref] = n.Parent
	}
	depth := 0
	for p := parents[ref]; p != "" && depth < 5; p = parents[p] {
		depth++
	}
	return depth
}

func noticeText(lang string, n service.Notice) string {
	switch n.Kind {
	case "due":
		return i18n.T(lang, "The due date is close or missed")
	case "reminder":
		return i18n.T(lang, "Time to return to an idea")
	case "unblocked":
		return i18n.T(lang, "A blocker of your issue changed")
	case "invited":
		return i18n.T(lang, "You are invited to %s", n.Get("name"))
	}
	who := n.Actor
	if who == "" {
		who = "goish"
	}
	if n.Agent() {
		if n.Kind == "agent" {
			who = i18n.T(lang, "Your agent")
		} else {
			who = i18n.T(lang, "Agent of %s", who)
		}
		if n.Get("change") == "created" {
			return i18n.T(lang, "%s created an issue", who)
		}
	}
	if n.Get("change") == "status" {
		if n.Get("to_group") == domain.GroupTesting || n.Get("to") == "Testing" {
			return i18n.T(lang, "%s handed the issue over for testing", who)
		}
		if to := n.Get("to"); to != "" {
			return i18n.T(lang, "%s moved the issue to %s", who, i18n.T(lang, to))
		}
	}
	if f := noticeTexts[n.Kind]; f != "" {
		return i18n.T(lang, f, who)
	}
	return i18n.T(lang, "Something changed")
}

func size(lang string, n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f %s", float64(n)/(1<<20), i18n.T(lang, "MB"))
	case n >= 1<<10:
		return fmt.Sprintf("%d %s", n>>10, i18n.T(lang, "KB"))
	}
	return fmt.Sprintf("%d %s", n, i18n.T(lang, "bytes"))
}

// level tells how much of one permission row a token has: 0 none, 1 read, 2 write.
func level(scopes []string, row access) int {
	has := func(l []string) bool {
		for _, s := range l {
			if !slices.Contains(scopes, s) {
				return false
			}
		}
		return len(l) > 0
	}
	switch {
	case has(row.Write):
		return 2
	case has(row.Read):
		return 1
	}
	return 0
}

func param(address, name string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Query().Get(name)
}

func columnID(c service.Column) string {
	if c.ID != nil {
		return c.ID.String()
	}
	return c.Group
}

var sections = map[string]string{"plan": "plan", "assigned": "plan", "issues": "plan", "inbox": "inbox", "notifications": "inbox", "held": "inbox", "ideas": "ideas", "idea": "ideas", "idea-convert": "ideas", "favorites": "favorites", "projects": "projects", "project-new": "projects", "chat": "codex", "agent-runs": "codex", "codex": "codex", "settings": "settings", "token": "settings", "admin": "admin", "search": "search"}

// section tells the navigation which entry a page belongs to.
func section(page string) string { return sections[page] }

type pair struct{ Name, Value string }

// pairs flattens a preview of an agent's request into readable lines.
func pairs(fields map[string]any) []pair {
	out := []pair{}
	for name, v := range fields {
		s, ok := v.(string)
		if !ok {
			b, err := json.MarshalIndent(v, "", "  ")
			if err != nil {
				continue
			}
			s = string(b)
		}
		if s != "" && s != "null" && s != "[]" {
			out = append(out, pair{strings.ReplaceAll(name, "_", " "), s})
		}
	}
	slices.SortFunc(out, func(a, b pair) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// withQuery changes some parameters of an address and drops the page position.
func withQuery(u string, pairs ...string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	q := p.Query()
	q.Del("cursor")
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			q.Del(pairs[i])
		} else {
			q.Set(pairs[i], pairs[i+1])
		}
	}
	p.RawQuery = q.Encode()
	return p.String()
}
