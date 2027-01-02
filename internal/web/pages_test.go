package web

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

func TestSelectedColumn(t *testing.T) {
	d := boardData{Mode: "plan", Board: service.Board{Columns: []service.Column{{Group: "backlog"}, {Group: "todo"}, {Group: "in_progress"}}}}
	if d.SelectedColumn("/") != "todo" || d.SelectedColumn("/?col=in_progress") != "in_progress" {
		t.Fatal("wrong personal tab")
	}
	d.Mode = "projects"
	if d.SelectedColumn("/all") != "in_progress" {
		t.Fatal("wrong shared tab")
	}
	d.Columns = d.Columns[:1]
	if d.SelectedColumn("/?col=todo") != "backlog" {
		t.Fatal("no visible column after filtering")
	}
}

func TestMobileNavigation(t *testing.T) {
	assets, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("").Funcs(functions("en", assets, time.Now)).ParseFS(templateFS, "templates/*.html"))
	render := func(name string, v View) string {
		t.Helper()
		var html strings.Builder
		if err := tmpl.ExecuteTemplate(&html, name, v); err != nil {
			t.Fatal(err)
		}
		return html.String()
	}
	if render("tabbar", View{}) != "" {
		t.Fatal("guest has private navigation")
	}
	for _, page := range []string{"chat", "agent-runs", "codex"} {
		v := View{Name: page, User: &Person{Chat: true}}
		bar := render("tabbar", v)
		if !strings.Contains(bar, `href="/codex" aria-current="page"`) || strings.Contains(bar, `href="/search"`) || strings.Count(bar, "<a ") != 5 {
			t.Errorf("%s: %s", page, bar)
		}
	}
	if !strings.Contains(render("menu", View{User: &Person{Chat: true}}), `href="/search"`) {
		t.Fatal("missing search in account menu")
	}
	bar := render("tabbar", View{Name: "search", User: &Person{}})
	if strings.Contains(bar, `href="/codex"`) || !strings.Contains(bar, `href="/search" aria-current="page"`) {
		t.Fatalf("no chat access: %s", bar)
	}
}

func TestAssigneeOptions(t *testing.T) {
	assets, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("").Funcs(functions("en", assets, time.Now)).ParseFS(templateFS, "templates/*.html"))
	members := []db.ListMembersRow{{Login: "alex", Name: "Alex Smith", Role: "owner"}, {Login: "reader", Role: "reporter"}}
	for _, tc := range []struct {
		edit       bool
		name, none string
	}{{true, "assignee:null", ""}, {false, "assignee:o", "-"}} {
		var html strings.Builder
		if err := tmpl.ExecuteTemplate(&html, "assignee", map[string]any{"Members": members, "Selected": "alex", "Edit": tc.edit}); err != nil {
			t.Fatal(err)
		}
		result := html.String()
		if strings.Contains(result, "reader") || !strings.Contains(result, `data-name="Alex Smith" selected`) || !strings.Contains(result, `name="`+tc.name+`"`) || !strings.Contains(result, `<option value="`+tc.none+`">`) {
			t.Errorf("wrong assignee choices: %s", result)
		}
	}
}

func TestInboxNavigationCountsOnlyTriage(t *testing.T) {
	assets, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("").Funcs(functions("en", assets, time.Now)).ParseFS(templateFS, "templates/*.html"))
	for _, n := range []int64{0, 2} {
		v := View{Name: "inbox", User: &Person{}, Counters: service.Counters{Triage: n, Unread: 11}}
		for _, name := range []string{"part/side", "tabbar", "inbox-tabs"} {
			var b strings.Builder
			if err := tmpl.ExecuteTemplate(&b, name, v); err != nil {
				t.Fatal(err)
			}
			html := b.String()
			if !strings.Contains(html, `href="/inbox" aria-current="page"`) || strings.Contains(html, ">0<") || strings.Contains(html, ">2<") != (n > 0) || strings.Contains(html, ">11<") != (name == "inbox-tabs") || strings.Contains(html, ">13<") {
				t.Fatalf("%s: %s", name, html)
			}
		}
	}
}

func TestPanelCodexAnswers(t *testing.T) {
	assets, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("").Funcs(functions("en", assets, time.Now)).ParseFS(templateFS, "templates/*.html"))
	for _, public := range []bool{false, true} {
		project := &Project{}
		if public {
			project.Visibility = "public"
		}
		for _, editable := range []bool{true, false} {
			d := issueData{Analysis: service.AnalysisView{State: "ready", CanRevise: editable, Revision: 3, Result: &domain.Draft{Type: "task", Priority: "normal", Questions: []string{"A?", "B?"}}}}
			d.Project = "DEMO"
			d.Number = 7
			v := View{User: &Person{}, Project: project, Data: d}
			for _, name := range []string{"part/inside", "issue/props"} {
				var b strings.Builder
				if err := tmpl.ExecuteTemplate(&b, name, v); err != nil {
					t.Fatal(err)
				}
				html := b.String()
				if name == "part/inside" {
					prev := -1
					for _, part := range []string{"<h1>", "panel-actions", "data-questions", "panel-properties", "panel-discussion", "panel-codex", "prepared-DEMO-7", "part-agent"} {
						if n := strings.Index(html, part); n <= prev {
							t.Fatalf("missing or misplaced %s", part)
						} else {
							prev = n
						}
					}
					if strings.Contains(html, "<dt>Status</dt>") || strings.Contains(html, `id="panel-codex" open`) {
						t.Fatal("repeated status or expanded panel")
					}
				}
				if !strings.Contains(html, "B?") || (strings.Count(html, `name="answers:slots"`) == 2) != editable || strings.Contains(html, `name="confirm_public:b"`) != (editable && public) || strings.Contains(html, "/do/post/issues/DEMO-7/analysis/feedback") != editable {
					t.Fatalf("%s public=%v editor=%v: %s", name, public, editable, html)
				}
			}
		}
	}
}
