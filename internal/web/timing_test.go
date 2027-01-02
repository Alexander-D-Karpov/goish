package web

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTimingInBothPageLayouts(t *testing.T) {
	assets, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	pages := template.Must(template.New("").Funcs(functions("en", assets, time.Now)).ParseFS(templateFS, "templates/*.html"))
	template.Must(pages.Parse(`{{define "demo"}}<p>page</p>{{end}}{{define "demo/list"}}<p>part</p>{{end}}`))
	web := &Web{assets: assets, pages: map[string]*template.Template{"en": pages}}
	for _, tt := range []struct{ bare, partial bool }{{true, false}, {false, false}, {false, true}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if tt.partial {
			r.Header.Set("X-Part", "list")
		}
		v := View{Name: "demo", Lang: "en", Bare: tt.bare}
		if !v.Bare {
			v.User = &Person{Login: "reader"}
		}
		p := page{started: time.Now(), Request: r, w: w, web: web, view: v}
		if err := p.write(http.StatusOK, "demo"); err != nil {
			t.Fatal(err)
		}
		body := w.Body.String()
		if tt.partial {
			if strings.Contains(body, "data-ms") || w.Header().Get("Link") != "" {
				t.Fatal("fragment includes page timing or a preload")
			}
			continue
		}
		if strings.Count(body, `class="timing num"`) != 1 || !strings.Contains(body, `data-ms="before"`) || !strings.Contains(body, `data-ms="paint"`) {
			t.Fatal("missing or duplicate page timing")
		}
		css := assets.URL("css/app.css")
		if w.Header().Get("Link") != "<"+css+">; rel=preload; as=style" || strings.Count(body, css) != 1 || !strings.Contains(w.Header().Get("Server-Timing"), "render;dur=") {
			t.Fatal("missing or inconsistent page timings and CSS preload")
		}
	}
}
