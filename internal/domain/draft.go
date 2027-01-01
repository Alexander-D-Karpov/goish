package domain

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Draft is what Codex returns for one report; it follows api/schemas/triage-v1.json.
type Draft struct {
	Format         int         `json:"format_version"`
	Title          string      `json:"title"`
	Type           string      `json:"type"`
	Component      string      `json:"component"`
	Summary        string      `json:"summary"`
	Impact         string      `json:"impact"`
	Steps          []string    `json:"steps"`
	Scenario       string      `json:"scenario"`
	Observed       string      `json:"observed"`
	Expected       string      `json:"expected"`
	Acceptance     []string    `json:"acceptance"`
	Checklist      []string    `json:"checklist"`
	Priority       string      `json:"priority"`
	PriorityReason string      `json:"priority_reason"`
	Severity       string      `json:"severity"`
	Estimate       *Estimate   `json:"estimate"`
	Links          []DraftLink `json:"links"`
	CodeStatus     string      `json:"code_status"`
	Evidence       []Evidence  `json:"evidence"`
	Questions      []string    `json:"questions"`
	Decisions      []string    `json:"decisions,omitempty"`
}

type DraftLink struct {
	Key      string `json:"key"`
	Relation string `json:"relation"`
	Reason   string `json:"reason"`
}

type Evidence struct {
	Path  string `json:"path"`
	Start int    `json:"start_line"`
	End   int    `json:"end_line"`
	Note  string `json:"note"`
	SHA   string `json:"sha,omitempty"`
	URL   string `json:"url,omitempty"`
}

// CodeNote is the private half of an analysis for people who may read the code.
type CodeNote struct {
	Summary        string     `json:"summary"`
	Priority       string     `json:"priority"`
	PriorityReason string     `json:"priority_reason"`
	Estimate       *Estimate  `json:"estimate"`
	CodeStatus     string     `json:"code_status"`
	Evidence       []Evidence `json:"evidence"`
	Decisions      []string   `json:"decisions,omitempty"`
}

var Relations = []string{"related", "duplicate", "blocked_by", "blocks", "regression"}

// Check repeats the schema on our side and removes links and evidence the server did not offer.
func (d *Draft) Check(allowed map[string]bool, code func(Evidence) bool) error {
	bad := func(what string) error { return fmt.Errorf("codex result: %s", what) }
	if d.Format != 1 {
		return bad("unknown format")
	}
	title, err := Title("title", d.Title)
	if err != nil {
		return bad("title")
	}
	d.Title = title
	if !In(WorkTypes, d.Type) || !In(Priorities, d.Priority) {
		return bad("type or priority")
	}
	if d.Type != TypeBug || !In(Severities, d.Severity) {
		d.Severity = ""
	}
	for _, s := range []*string{&d.Component, &d.Summary, &d.Impact, &d.Scenario, &d.Observed, &d.Expected, &d.PriorityReason} {
		if utf8.RuneCountInString(*s) > 4000 || strings.ContainsRune(*s, 0) {
			return bad("text is too long")
		}
		*s = strings.TrimSpace(*s)
	}
	if d.Summary == "" {
		return bad("summary")
	}
	for _, l := range []*[]string{&d.Steps, &d.Acceptance, &d.Checklist} {
		*l = lines(*l, 20, 500)
	}
	d.Questions = lines(d.Questions, 3, 500)
	if d.Estimate != nil {
		if err := d.Estimate.Validate(); err != nil {
			return bad("estimate")
		}
	}
	links := d.Links
	d.Links = []DraftLink{}
	for _, l := range links {
		if allowed[l.Key] && In(Relations, l.Relation) && len(d.Links) < 10 {
			l.Reason = Shorten(l.Reason, 500)
			d.Links = append(d.Links, l)
		}
	}
	d.Evidence, d.CodeStatus = checkEvidence(d.Evidence, d.CodeStatus, code)
	return nil
}

func (n *CodeNote) Check(code func(Evidence) bool) error {
	if !In(Priorities, n.Priority) || utf8.RuneCountInString(n.Summary) > 8000 {
		return fmt.Errorf("codex note: priority or summary")
	}
	if n.Estimate != nil {
		if err := n.Estimate.Validate(); err != nil {
			return fmt.Errorf("codex note: estimate")
		}
	}
	n.Evidence, n.CodeStatus = checkEvidence(n.Evidence, n.CodeStatus, code)
	return nil
}

func checkEvidence(in []Evidence, status string, code func(Evidence) bool) ([]Evidence, string) {
	out := []Evidence{}
	for _, e := range in {
		if code != nil && len(out) < 20 && code(e) {
			e.Note = Shorten(e.Note, 500)
			out = append(out, e)
		}
	}
	switch {
	case code == nil:
		return out, "unavailable"
	case len(out) == 0:
		return out, "no_match"
	case status != "reviewed" && status != "no_match":
		return out, "reviewed"
	}
	return out, "reviewed"
}

func lines(in []string, count, size int) []string {
	out := []string{}
	for _, s := range in {
		if s = Shorten(s, size); s != "" && len(out) < count && !In(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func cyrillic(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) >= 0
}

// Markdown keeps implementation evidence in the analysis and describes the work on the card.
func (d *Draft) Markdown() string {
	names := []string{"Context and impact", "Steps to reproduce", "Scenario", "What happens", "What is expected", "Done when", "Open questions"}
	if cyrillic(d.Title + d.Summary) {
		names = []string{"Контекст и влияние", "Как воспроизвести", "Сценарий использования", "Что происходит", "Что ожидается", "Критерии готовности", "Открытые вопросы"}
	}
	var b strings.Builder
	b.WriteString(d.Summary)
	section := func(name, text string) {
		if text != "" {
			b.WriteString("\n\n## " + name + "\n\n" + text)
		}
	}
	list := func(mark string, items []string) string {
		var l strings.Builder
		for n, s := range items {
			if mark == "1" {
				fmt.Fprintf(&l, "%d. %s\n", n+1, s)
			} else {
				l.WriteString("- " + s + "\n")
			}
		}
		return strings.TrimRight(l.String(), "\n")
	}
	if d.Type != TypeBug {
		work, checks := "What to do", "How to verify"
		if cyrillic(d.Title + d.Summary) {
			work, checks = "Что сделать", "Как проверить"
		}
		section(work, list("-", d.Steps))
		section(checks, list("-", d.Acceptance))
		// The analysis keeps any questions for the author separately.
		return b.String()
	}
	section(names[0], d.Impact)
	section(names[1], list("1", d.Steps))
	section(names[2], d.Scenario)
	section(names[3], d.Observed)
	section(names[4], d.Expected)
	section(names[5], list("-", d.Acceptance))
	section(names[6], list("-", d.Questions))
	return b.String()
}
