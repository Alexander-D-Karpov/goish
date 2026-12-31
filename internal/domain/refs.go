package domain

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type Ref struct {
	Project string
	Number  int32
}

func (r Ref) String() string {
	if r.Project == "" {
		return strconv.Itoa(int(r.Number))
	}
	return r.Project + "-" + strconv.Itoa(int(r.Number))
}

var (
	fullRef  = regexp.MustCompile(`^#?([A-Za-z][A-Za-z0-9]{1,11})-([0-9]{1,9})$`)
	shortRef = regexp.MustCompile(`^#?([0-9]{1,9})$`)
	inText   = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_/@.-])#?([A-Za-z][A-Za-z0-9]{1,11})-([0-9]{1,9})(?:$|[^\p{L}\p{N}_@-])`)
	fence    = regexp.MustCompile("(?s)```.*?(?:```|$)|`[^`\n]*`")
	linked   = regexp.MustCompile(`\[[^\]]*\]\([^)]*\)|https?://\S+|\S+@\S+`)
)

func ref(project, number string) (Ref, bool) {
	n, err := strconv.Atoi(number)
	if err != nil || n <= 0 || n > 1<<31-1 {
		return Ref{}, false
	}
	return Ref{strings.ToUpper(project), int32(n)}, true
}

func ParseRef(input, baseURL string) (Ref, bool) {
	input = strings.TrimSpace(input)
	if strings.Contains(input, "://") {
		base, err := url.Parse(baseURL)
		u, err2 := url.Parse(input)
		if err != nil || err2 != nil || u.Host != base.Host || !strings.HasPrefix(u.Path, "/i/") {
			return Ref{}, false
		}
		input = strings.TrimPrefix(u.Path, "/i/")
	}
	if m := fullRef.FindStringSubmatch(input); m != nil {
		return ref(m[1], m[2])
	}
	if m := shortRef.FindStringSubmatch(input); m != nil {
		return ref("", m[1])
	}
	return Ref{}, false
}

func FindRefs(text string) []Ref {
	text = linked.ReplaceAllString(fence.ReplaceAllString(text, " "), " ")
	return collectRefs(text)
}

func CommitRefs(message string) []Ref { return collectRefs(message) }

var branchTail = regexp.MustCompile(`([A-Za-z][A-Za-z0-9]{1,11}-[0-9]{1,9})[-_/]`)

// BranchRefs reads names like "fix/AEGO-12-crash".
func BranchRefs(branch string) []Ref {
	return collectRefs(strings.ReplaceAll(branchTail.ReplaceAllString(branch, "$1 "), "/", " "))
}

func collectRefs(text string) []Ref {
	var out []Ref
	seen := map[Ref]bool{}
	for len(text) > 0 && len(out) < 50 {
		m := inText.FindStringSubmatchIndex(text)
		if m == nil {
			break
		}
		if r, ok := ref(text[m[2]:m[3]], text[m[4]:m[5]]); ok && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
		text = text[m[5]:]
	}
	return out
}

var mention = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_@/.-])@([A-Za-z0-9][A-Za-z0-9-]{0,38})`)

func FindMentions(text string) []string {
	text = fence.ReplaceAllString(text, " ")
	var out []string
	for _, m := range mention.FindAllStringSubmatch(text, 20) {
		out = append(out, strings.ToLower(strings.TrimRight(m[1], "-")))
	}
	return out
}
