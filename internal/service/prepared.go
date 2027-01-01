package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type ApplyAnalysis struct {
	Version int64    `json:"version"`
	Fields  []string `json:"fields" jsonschema:"title, type, body, priority, severity, estimate or checklist"`
}

// applyDraft copies chosen fields into the issue and remembers the previous values.
func (tx *Tx) applyDraft(ctx context.Context, i *db.Issue, d domain.Draft, take func(string) bool) ([]string, error) {
	done := []string{}
	put := func(field, reason, previous, next string, apply func()) error {
		if previous == next || !take(field) {
			return nil
		}
		if err := tx.mark(ctx, *i, field, reason, previous); err != nil {
			return err
		}
		apply()
		done = append(done, field)
		return nil
	}
	was := *i
	if i.SourceText == "" {
		i.SourceText = i.Body
	}
	steps := []error{
		put("title", "", i.Title, d.Title, func() { i.Title = d.Title }),
		put("type", "", i.Type, d.Type, func() {
			if isWork(i.Type) {
				i.Type, i.TypeGuess = d.Type, false
			}
		}),
		put("body", "", i.Body, d.Markdown(), func() { i.Body = d.Markdown() }),
		put("priority", d.PriorityReason, i.Priority, d.Priority, func() { i.Priority = d.Priority }),
	}
	if i.Type != domain.TypeBug {
		i.Severity = nil
	} else if d.Severity != "" {
		steps = append(steps, put("severity", "", deref(i.Severity), d.Severity, func() { i.Severity = &d.Severity }))
	}
	if d.Estimate != nil {
		steps = append(steps, put("estimate", d.Estimate.Reason, string(raw(estimateOf(*i))), string(raw(d.Estimate)), func() { setEstimate(i, d.Estimate) }))
	}
	for _, err := range steps {
		if err != nil {
			return done, err
		}
	}
	if was.Title != i.Title || was.Body != i.Body {
		var editor *uuid.UUID
		if tx.actor.Source != domain.SourceCodex {
			editor = tx.actor.ID()
		}
		if err := tx.AddRevision(ctx, &i.ID, nil, editor, was.Title, was.Body); err != nil {
			return done, err
		}
	}
	if take("checklist") {
		n, err := tx.mergeChecklist(ctx, *i, d.Checklist)
		if err != nil {
			return done, err
		}
		if n > 0 {
			done = append(done, "checklist")
		}
	}
	return done, nil
}

// mergeChecklist never brings back items that people removed.
func (tx *Tx) mergeChecklist(ctx context.Context, i db.Issue, items []string) (int, error) {
	old, err := tx.AllChecklistTexts(ctx, i.ID)
	if err != nil {
		return 0, err
	}
	last, err := tx.LastChecklistPosition(ctx, i.ID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, text := range items {
		if slices.ContainsFunc(old, func(s string) bool { return strings.EqualFold(strings.TrimSpace(s), strings.TrimSpace(text)) }) || len(old)+n >= 100 {
			continue
		}
		n++
		if _, err := tx.addItem(ctx, i, text, last+rankStep*int64(n), nil); err != nil {
			return n, err
		}
	}
	return n, nil
}

// RevertField returns the value that Codex replaced.
func (s *Service) RevertField(ctx context.Context, a *Actor, ref, field string, version int64) (IssueRef, error) {
	return run(ctx, s, a, "revert_field", field, func(tx *Tx) (IssueRef, error) {
		i, x, err := tx.lock(ctx, ref, EditIssue, version)
		if err != nil {
			return IssueRef{}, err
		}
		all, err := tx.Provenance(ctx, i.ID)
		if err != nil {
			return IssueRef{}, err
		}
		n := slices.IndexFunc(all, func(p db.FieldProvenance) bool { return p.Field == field && p.Source == domain.SourceCodex })
		if n < 0 {
			return IssueRef{}, domain.Conflict("changed_since", "Someone already changed this field")
		}
		was := all[n].Previous
		switch field {
		case "title":
			i.Title = was
		case "body":
			i.Body = was
		case "type":
			i.Type = was
		case "priority":
			i.Priority = was
		case "severity":
			i.Severity = nil
			if was != "" {
				i.Severity = &was
			}
		case "estimate":
			setEstimate(&i, decode[*domain.Estimate](json.RawMessage(was)))
		default:
			return IssueRef{}, domain.ErrNotFound
		}
		if i.Type != domain.TypeBug {
			i.Severity = nil
		}
		if err := tx.mark(ctx, i, field, "", ""); err != nil {
			return IssueRef{}, err
		}
		if i, err = tx.save(ctx, i); err != nil {
			return IssueRef{}, err
		}
		return s.issueRef(x.Project, i), tx.record(ctx, i, "reverted", map[string]any{"field": field})
	})
}

func (s *Service) DismissLink(ctx context.Context, a *Actor, ref, target, relation string) error {
	_, err := run(ctx, s, a, "dismiss_link", []string{target, relation}, func(tx *Tx) (bool, error) {
		i, _, err := tx.open(ctx, ref, EditIssue)
		if err != nil {
			return false, err
		}
		o, _, err := tx.open(ctx, target, ReadIssues)
		if err != nil {
			return false, err
		}
		return true, tx.Dismiss(ctx, i.ID, o.ID, relation)
	})
	return err
}

func (tx *Tx) applyAutomatically(ctx context.Context, x Access, policy db.AnalysisPolicy, i *db.Issue, d domain.Draft, note *domain.CodeNote, revision bool) ([]string, error) {
	fields, err := tx.Provenance(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	locked := map[string]bool{}
	for _, f := range fields {
		locked[f.Field] = f.Locked
	}
	if revision {
		delete(locked, "body")
	}
	if note != nil {
		if note.Priority != "none" {
			d.Priority, d.PriorityReason = note.Priority, ""
		}
		if note.Estimate != nil {
			e := *note.Estimate
			e.Reason = ""
			d.Estimate = &e
		}
	}
	applied, err := tx.applyDraft(ctx, i, d, func(f string) bool {
		return !locked[f] && !(f == "priority" && d.Priority == "none") && !(f == "type" && !isWork(i.Type))
	})
	if err != nil {
		return applied, err
	}
	labels, err := tx.ListLabels(ctx, i.ProjectID)
	if err != nil {
		return applied, err
	}
	for _, l := range labels {
		if strings.EqualFold(l.Name, d.Component) {
			if err := tx.AddLabel(ctx, i.ProjectID, i.ID, l.ID); err != nil {
				return applied, err
			}
		}
	}
	gone, err := tx.Dismissed(ctx, i.ID)
	if err != nil {
		return applied, err
	}
	for _, l := range d.Links {
		if l.Relation != "related" || slices.ContainsFunc(gone, func(g db.DismissedRow) bool { return g.Key == l.Key }) {
			continue
		}
		o, err := tx.s.issueByRef(ctx, tx.Queries, l.Key)
		if err != nil || o.ProjectID != i.ProjectID || o.HiddenAt != nil {
			continue
		}
		if _, err := tx.link(ctx, *i, o, LinkInput{Kind: "related", Reason: l.Reason}); err != nil {
			return applied, err
		}
	}
	if policy.AskAuthor && i.Intake == domain.IntakePending && len(d.Questions) > 0 && !i.NeedsReply && i.RepliedAt == nil {
		i.NeedsReply = true
		saved, err := tx.save(ctx, *i)
		if err != nil {
			return applied, err
		}
		*i = saved
		if _, err := tx.comment(ctx, x, *i, AddComment{Body: d.Questions[0]}, "question"); err != nil {
			return applied, err
		}
	}
	return applied, nil
}

func (s *Service) ApplyAnalysis(ctx context.Context, a *Actor, ref string, in ApplyAnalysis) (IssueRef, error) {
	return run(ctx, s, a, "apply_analysis", in, func(tx *Tx) (IssueRef, error) {
		i, x, err := tx.lock(ctx, ref, EditIssue, in.Version)
		if err != nil {
			return IssueRef{}, err
		}
		an, err := tx.LatestAnalysis(ctx, i.ID)
		if err != nil || len(an.Result) == 0 {
			return IssueRef{}, domain.ErrNotFound
		}
		d := decode[domain.Draft](an.Result)
		if domain.In(in.Fields, "priority") {
			if err := x.check(PrioritizeIssue); err != nil {
				return IssueRef{}, err
			}
		}
		if domain.In(in.Fields, "estimate") {
			if err := x.check(EstimateIssue); err != nil {
				return IssueRef{}, err
			}
		}
		done, err := tx.applyDraft(ctx, &i, d, func(field string) bool { return domain.In(in.Fields, field) })
		if err != nil {
			return IssueRef{}, err
		}
		if i, err = tx.save(ctx, i); err != nil {
			return IssueRef{}, err
		}
		if err := tx.SetApplied(ctx, an.ID, append(an.Applied, done...)); err != nil {
			return IssueRef{}, err
		}
		return s.issueRef(x.Project, i), tx.record(ctx, i, "prepared", map[string]any{"applied": done})
	})
}
