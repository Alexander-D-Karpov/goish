package web

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/service"
)

func TestUsageWindows(t *testing.T) {
	tmpl := template.Must(template.New("").Funcs(functions("ru", nil, time.Now)).ParseFS(templateFS, "templates/*.html"))
	reset := time.Date(2027, 1, 8, 1, 11, 0, 0, time.UTC)
	data := struct {
		Usage  service.Usage
		Limits []codex.Window
	}{
		service.Usage{Period: "7d", From: "2027-01-01", To: "2027-01-07", Days: 7, Tokens: 1500, Budget: 12000},
		[]codex.Window{{Used: 23, Minutes: 300}, {Used: 9, Minutes: 10080, ResetsAt: &reset}},
	}
	var html strings.Builder
	if err := tmpl.ExecuteTemplate(&html, "usage", View{Data: data}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"12,5%", "23%", "9%", "5 ч", "7 дней", "08.01.2027 · 01:11", "01.01.2027 – 07.01.2027 UTC"} {
		if !strings.Contains(html.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}
