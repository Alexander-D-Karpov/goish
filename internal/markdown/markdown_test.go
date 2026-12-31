package markdown

import (
	"strings"
	"testing"

	"go.akarpov.ru/goish/internal/domain"
)

func TestHTML(t *testing.T) {
	r := New("https://issues.test")
	resolve := func([]domain.Ref) map[string]Link {
		return map[string]Link{"AEGO-1": {Title: `A "title" <b>`}, "AEGO-2": {Closed: true}}
	}
	for _, row := range []struct{ in, has, hasNot string }{
		{"<script>alert(1)</script>", "", "<script"},
		{"<img src=x onerror=alert(1)>", "", "<img"},
		{"[x](javascript:alert(1))", "", "javascript:"},
		{"[x](data:text/html,1)", "", "data:"},
		{"![pic](https://evil.test/a.png)", `href="https://evil.test/a.png"`, "<img"},
		{"see aego-1, and AEGO-2.", `href="/i/AEGO-1"`, `<b>`},
		{"see AEGO-2", `class="key closed"`, ""},
		{"see AEGO-3", "AEGO-3", "/i/AEGO-3"},
		{"`AEGO-1`", "<code>AEGO-1</code>", "/i/"},
		{"[AEGO-1](https://other.test)", `rel="nofollow noreferrer noopener"`, "/i/"},
		{"- [x] done", `type="checkbox"`, ""},
		{"a\nb", "<br", ""},
		{"<a href=\"/x\" style=\"x\">", "", "style="},
	} {
		got := string(r.HTML(row.in, resolve))
		if row.has != "" && !strings.Contains(got, row.has) {
			t.Errorf("%q: %s has no %s", row.in, got, row.has)
		}
		if row.hasNot != "" && strings.Contains(got, row.hasNot) {
			t.Errorf("%q: %s has %s", row.in, got, row.hasNot)
		}
	}
}
