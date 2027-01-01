package web

import (
	"testing"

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
