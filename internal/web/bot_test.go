package web

import (
	"html/template"
	"strings"
	"testing"
	"time"
)

func TestCodexAvatar(t *testing.T) {
	assets, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("").Funcs(functions("en", assets, time.Now)).ParseFS(templateFS, "templates/*.html"))
	icon := assets.URL("img/codex.svg")
	if icon == "/assets/" {
		t.Fatal("Codex icon missing")
	}
	for _, name := range []string{"Codex", "codex", "goish", "Other client"} {
		var html strings.Builder
		if err := tmpl.ExecuteTemplate(&html, "bot", name); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(html.String(), icon) != strings.EqualFold(name, "codex") {
			t.Errorf("unexpected avatar for %q: %s", name, html.String())
		}
	}
}
