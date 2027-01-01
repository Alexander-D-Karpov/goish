package domain

import (
	"strings"
	"testing"
)

func TestWorkDraftDescribesDeliverables(t *testing.T) {
	for _, typ := range []string{TypeTask, TypeFeature, TypeImprovement} {
		d := Draft{
			Type: typ, Summary: "Показать трафик по проектам.",
			Steps:      []string{"Добавить выбор периода.", "Разделить источники."},
			Acceptance: []string{"При выборе проекта видны только его запросы."},
			Impact:     "Команда", Scenario: "Сценарий", Expected: "Повтор",
			Questions: []string{"Как назвать функцию?"}, Evidence: []Evidence{{Path: "internal/main.go"}},
		}
		want := "Показать трафик по проектам.\n\n## Что сделать\n\n- Добавить выбор периода.\n- Разделить источники.\n\n## Критерии готовности (DoD)\n\n- При выборе проекта видны только его запросы."
		if got := d.Markdown(); got != want {
			t.Errorf("%s: %q", typ, got)
		}
	}
	d := Draft{Type: TypeTask, Summary: "Add a project filter."}
	if got := d.Markdown(); got != d.Summary {
		t.Errorf("empty sections: %q", got)
	}
}

func TestBugDraftPreservesReproduction(t *testing.T) {
	d := Draft{Type: TypeBug, Summary: "Export fails.", Steps: []string{"Open a report.", "Click export."}, Observed: "Error 500", Expected: "CSV file"}
	if got := d.Markdown(); !strings.Contains(got, "## Steps to reproduce\n\n1. Open a report.\n2. Click export.") || !strings.Contains(got, "Error 500") || !strings.Contains(got, "CSV file") {
		t.Fatal(got)
	}
}
