package web

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"go.akarpov.ru/goish/internal/service"
)

func TestClientSetup(t *testing.T) {
	a, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"en", "ru"} {
		tmpl := template.Must(template.New("").Funcs(functions(lang, a, time.Now)).ParseFS(templateFS, "templates/*.html"))
		for _, hasToken := range []bool{false, true} {
			d := accountData{}
			if hasToken {
				d.Tokens = []service.TokenView{{Name: "Local", Kind: "mcp", Scopes: []string{"issues:read"}, Projects: []string{"ONE", "TWO", "THREE", "FOUR"}, Secret: "MUST_NOT_BE_SHOWN", ExpiresAt: time.Now().Add(-time.Hour)}}
			}
			v := View{Data: d, base: "https://issues.example.com"}
			var out strings.Builder
			if err := tmpl.ExecuteTemplate(&out, "set-tokens", v); err != nil {
				t.Fatal(err)
			}
			text := out.String()
			for _, part := range []string{"codex mcp add", "claude mcp add", "opencode mcp add", "https://issues.example.com/mcp", ".claude/skills/goish", ".codex/skills/goish", ".config/opencode/skills/goish"} {
				if !strings.Contains(text, part) {
					t.Fatal(lang, part)
				}
			}
			if strings.Count(text, "data-copy=") != 6 || strings.Contains(text, "MUST_NOT_BE_SHOWN") || strings.Contains(text, "FOUR") != hasToken || strings.Contains(text, "/rotate") != hasToken || strings.Contains(text, "issues:read") != hasToken {
				t.Fatalf("unexpected token UI for %s, token=%v", lang, hasToken)
			}
		}
	}
}
