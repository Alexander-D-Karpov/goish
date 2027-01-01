package service

import (
	"context"
	"github.com/google/uuid"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

func labelKey(name string) string {
	k := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '+' || r == '#' {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
	switch k {
	case "docs", "doc", "документация", "documentation":
		return "documentation"
	case "интерфейс", "ui", "interface":
		return "ui"
	case "агенты", "агент", "agent", "agents", "codex":
		return "agents"
	case "мобильный", "mobile", "мобильнаяверсия":
		return "mobile"
	case "интеграция", "интеграции", "integrations", "integration":
		return "integrations"
	case "audio", "аудио", "звук":
		return "audio"
	case "ml", "machinelearning", "машинноеобучение":
		return "ml"
	case "performance", "производительность":
		return "performance"
	case "notifications", "уведомления":
		return "notifications"
	}
	return k
}
func findLabel(labels []db.Label, name string) (db.Label, bool) {
	for _, l := range labels {
		if strings.EqualFold(l.Name, name) {
			return l, true
		}
	}
	for _, l := range labels {
		if labelKey(l.Name) == labelKey(name) {
			return l, true
		}
	}
	return db.Label{}, false
}

// Hold the project lock across matching and creation so simultaneous chats reuse one ID.
func (tx *Tx) ensureLabel(ctx context.Context, x Access, all []db.Label, name string) (db.Label, error) {
	if e := x.check(Configure); e != nil {
		return db.Label{}, e
	}
	name = strings.Join(strings.Fields(name), " ")
	if l, found := findLabel(all, name); found {
		return l, nil
	}
	if len(strings.Fields(name)) > 3 || utf8.RuneCountInString(name) > 32 || utf8.RuneCountInString(labelKey(name)) < 2 || strings.ContainsAny(name, "/@:") {
		return db.Label{}, domain.Invalid("name", "Choose a short reusable label")
	}
	return tx.CreateLabel(ctx, x.Project.ID, name, domain.Hues[len(all)%len(domain.Hues)])
}
func (s *Service) EnsureLabel(ctx context.Context, a *Actor, key, name string) (LabelView, error) {
	return run(ctx, s, a, "ensure_label", []string{key, name}, func(tx *Tx) (LabelView, error) {
		x, err := s.lockedProject(ctx, tx, key, Configure, -1)
		if err != nil {
			return LabelView{}, err
		}
		all, err := tx.ListLabels(ctx, x.Project.ID)
		if err != nil {
			return LabelView{}, err
		}
		l, err := tx.ensureLabel(ctx, x, all, name)
		return LabelView{l.ID, l.Name, l.Hue}, err
	})
}
func (tx *Tx) createFromChat(ctx context.Context, act ChatAction) (string, error) {
	x, err := tx.s.lockedProject(ctx, tx, strings.ToUpper(act.Project), EditIssue, -1)
	if err != nil {
		return "", err
	}
	all, err := tx.ListLabels(ctx, x.Project.ID)
	if err != nil {
		return "", err
	}
	var labels []uuid.UUID
	for _, name := range act.Labels {
		if l, ok := findLabel(all, name); ok && !slices.Contains(labels, l.ID) {
			labels = append(labels, l.ID)
		}
	}
	if act.NewLabel != "" && len(labels) < 3 && x.Can(Configure) {
		l, err := tx.ensureLabel(ctx, x, all, act.NewLabel)
		if err != nil {
			return "", err
		}
		if !slices.Contains(labels, l.ID) {
			labels = append(labels, l.ID)
		}
	}
	if err := tx.chatAssignee(ctx, x, act); err != nil {
		return "", err
	}
	i, err := tx.createIssue(ctx, x, CreateIssue{Assignee: act.Assignee, Type: act.Type, Title: act.Title, Body: act.Body, Priority: act.Priority, Severity: act.Severity, Group: act.Group, DueOn: act.DueOn, Labels: labels, Checklist: act.Checklist, Estimate: act.Estimate, Decisions: parseIDs(act.Decisions)})
	if err != nil {
		return "", err
	}
	return tx.s.issueRef(x.Project, i).Key, nil
}
