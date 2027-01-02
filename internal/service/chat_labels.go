package service

import (
	"context"
	"errors"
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
	case "docs", "doc", "документация", "documentation", "godoc":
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

func validChatLabel(name string) bool {
	return len(strings.Fields(name)) <= 3 && utf8.RuneCountInString(name) <= 32 && utf8.RuneCountInString(labelKey(name)) >= 2 && !strings.ContainsAny(name, "/@:")
}

// PrepareLabels validates the proposal while Codex can still correct it. The
// transaction rechecks the live project catalog and permissions on approval.
func (p AgentPlace) PrepareLabels(a *ChatAction) error {
	all := make([]db.Label, len(p.Labels))
	for i, name := range p.Labels {
		all[i].Name = name
	}
	names := []string{}
	proposed := strings.Join(strings.Fields(a.NewLabel), " ")
	for _, name := range a.Labels {
		l, ok := findLabel(all, name)
		if !ok {
			if proposed != "" && labelKey(name) == labelKey(proposed) {
				continue
			}
			return errors.New("use exact existing project labels in labels and only one missing category in new_label if allowed")
		}
		if !slices.Contains(names, l.Name) {
			names = append(names, l.Name)
		}
	}
	if proposed != "" {
		if l, ok := findLabel(all, proposed); ok {
			if !slices.Contains(names, l.Name) {
				names = append(names, l.Name)
			}
			proposed = ""
		} else if !p.CanCreateLabel || !validChatLabel(proposed) {
			return errors.New("choose a short reusable new_label only when can_create_label is true")
		}
	}
	if len(names) > 3 || len(names) == 3 && proposed != "" {
		return errors.New("choose at most three labels including new_label")
	}
	if len(names) == 0 && proposed == "" && p.CanCreateLabel {
		return errors.New("each create_issue needs a relevant project label or a short reusable new_label")
	}
	a.Labels, a.NewLabel = names, proposed
	return nil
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
	if !validChatLabel(name) {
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
	labels, err := tx.chatLabels(ctx, x, act)
	if err != nil {
		return "", err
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

func (tx *Tx) chatLabels(ctx context.Context, x Access, act ChatAction) ([]uuid.UUID, error) {
	all, err := tx.ListLabels(ctx, x.Project.ID)
	if err != nil {
		return nil, err
	}
	var labels []uuid.UUID
	for _, name := range act.Labels {
		l, ok := findLabel(all, name)
		if !ok {
			return nil, domain.Invalid("labels", "Choose labels of this project")
		}
		if !slices.Contains(labels, l.ID) {
			labels = append(labels, l.ID)
		}
	}
	if act.NewLabel != "" {
		l, err := tx.ensureLabel(ctx, x, all, act.NewLabel)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(labels, l.ID) {
			labels = append(labels, l.ID)
		}
	}
	if len(labels) > 3 {
		return nil, domain.Invalid("labels", "Choose up to three labels")
	}
	return labels, nil
}
