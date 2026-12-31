package i18n

import (
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var (
	quoted   = `("(?:[^"\\]|\\.)*")`
	inPages  = regexp.MustCompile(`(?:\b(?:t|n)|\$n) ` + quoted)
	inLists  = regexp.MustCompile(`\bopts((?: "[^"]*")+)`)
	inScript = regexp.MustCompile(`\bt\(` + quoted)
	inGo     = []*regexp.Regexp{
		regexp.MustCompile(`\b[TN]\(lang, ` + quoted), regexp.MustCompile(`\bunit\(lang, [^"]*` + quoted),
		regexp.MustCompile(`i18n\.[TN]\((?:\w+\.)*\w+, ` + quoted), regexp.MustCompile(`\bp\.t\(` + quoted), regexp.MustCompile(`Message: +` + quoted), regexp.MustCompile(`Text: +` + quoted), regexp.MustCompile(`WithMessage\(` + quoted),
		regexp.MustCompile(`(?:domain\.)?(?:Invalid|Conflict)\("[^"]*", ` + quoted),
	}
	inMaps = regexp.MustCompile(`(?s)var \w*(?:Names|Texts|headlines|confidence|Rows|digestLines)\b.*?\n\}|(?m)^\t(?:\w+Names|confidence) += .*$`)
	values = regexp.MustCompile(`: ` + quoted + `|\{` + quoted + `, ` + quoted)
	parts  = map[string][]string{
		"checks ": {"success", "failure", "pending"}, "pull ": {"open", "closed", "merged"}, "field ": {"title", "body", "type", "priority", "severity", "estimate", "checklist"},
		"scope ": {"delivery", "investigation"}, "git ": {"push", "pull_request", "checks", "release", "commit"}, "form ": {"bug", "feature", "improvement"}, "criterion ": {"pending", "pass", "fail"},
		"operation ": {"create_project", "convert_idea", "batch_update_issues", "apply_epic_decomposition"}, "action ": {"create_issue", "create_tree", "update_issue", "comment", "link"}, "state ": {"skipped", "undone", "running"},
	}
)

func read(t *testing.T, suffix string, use func(string)) {
	t.Helper()
	err := fs.WalkDir(os.DirFS("../.."), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && slices.Contains([]string{"vendor", "client", ".git", "tools", "schema", "mcpserver"}, d.Name()) {
			return fs.SkipDir
		}
		if strings.HasSuffix(p, suffix) && !strings.HasSuffix(p, "_test.go") && !strings.HasSuffix(p, ".gen.go") {
			b, err := os.ReadFile("../../" + p)
			use(string(b))
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// keys collects every phrase that a person can see.
func keys(t *testing.T) []string {
	var out []string
	word := regexp.MustCompile(`^[a-z0-9_]+$`)
	add := func(q string) {
		if s, err := strconv.Unquote(q); err == nil && strings.ContainsFunc(s, func(r rune) bool { return r >= 'A' && r <= 'z' }) {
			out = append(out, s)
		}
	}
	read(t, ".html", func(s string) {
		for _, m := range inPages.FindAllStringSubmatch(s, -1) {
			add(m[1])
		}
		for _, m := range inLists.FindAllStringSubmatch(s, -1) {
			for i, q := range regexp.MustCompile(quoted).FindAllString(m[1], -1) {
				if i%2 == 1 {
					add(q)
				}
			}
		}
	})
	read(t, ".js", func(s string) {
		for _, m := range inScript.FindAllStringSubmatch(s, -1) {
			add(m[1])
		}
	})
	read(t, ".go", func(s string) {
		for _, r := range inGo {
			for _, m := range r.FindAllStringSubmatch(s, -1) {
				add(m[1])
			}
		}
		for _, block := range inMaps.FindAllString(s, -1) {
			for _, m := range values.FindAllStringSubmatch(block, -1) {
				for _, q := range m[1:] {
					if w, err := strconv.Unquote(q); err == nil && !word.MatchString(w) {
						add(q)
					}
				}
			}
		}
	})
	for prefix, list := range parts {
		for _, p := range list {
			out = append(out, prefix+p)
		}
	}
	out = append(out, []string{"Steps to reproduce", "What did you do before it broke?", "Expected result", "Actual result", "System and version", "Problem", "What is hard to do today?", "Desired scenario", "Current scenario", "Expected change"}...)
	out = append(out, "This value has a wrong type", "This field cannot be set here")
	slices.Sort(out)
	return slices.Compact(out)
}

func TestRussianIsComplete(t *testing.T) {
	list := keys(t)
	if file := os.Getenv("GOISH_KEYS"); file != "" {
		if err := os.WriteFile(file, []byte(strings.Join(list, "\n")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for prefix, all := range parts {
		for _, p := range all {
			if en[prefix+p] == "" {
				t.Errorf("no English text for the code %q", prefix+p)
			}
		}
	}
	for _, k := range list {
		v := ru[k]
		if v == "" {
			t.Errorf("no translation: %q", k)
			continue
		}
		if strings.Contains(k, "|") && strings.Count(v, "|") != 2 {
			t.Errorf("a plural needs three forms: %q", k)
		}
		if strings.Count(k, "%")-strings.Count(k, "|%") != strings.Count(v, "%")-strings.Count(v, "|%") && !strings.Contains(k, "|") {
			t.Errorf("placeholders differ: %q", k)
		}
	}
}
