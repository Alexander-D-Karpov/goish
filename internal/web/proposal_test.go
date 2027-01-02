package web

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"go.akarpov.ru/goish/internal/service"
)

func TestChatProposalFields(t *testing.T) {
	assets, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("").Funcs(functions("en", assets, time.Now)).ParseFS(templateFS, "templates/*.html"))
	for _, h := range []string{"blue", "mint", ""} {
		style := chatStyle{}
		if h != "" {
			style = chatStyle{Hue: h, Labels: map[string]string{"Shared": h}, Avatars: map[string]string{"user": "123"}}
		}
		act := service.ChatAction{Kind: "create_issue", Project: "GI", Priority: "high", Assignee: "user", Labels: []string{"Shared"}, NewLabel: "New"}
		var b strings.Builder
		if err := tmpl.ExecuteTemplate(&b, "proposal-fields", map[string]any{"Action": act, "Style": style}); err != nil {
			t.Fatal(err)
		}
		html := b.String()
		if strings.Contains(html, "/avatar/123") != (h != "") || strings.Contains(html, "hue-"+h+" tinted") != (h != "") || !strings.Contains(html, "@user") || !strings.Contains(html, "+ New") || !strings.Contains(html, "Shared") {
			t.Fatal(html)
		}
	}
}
