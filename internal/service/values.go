package service

import (
	"context"
	"strings"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type SetPriority struct {
	Version  int64  `json:"version"`
	Priority string `json:"priority"`
	Reason   string `json:"reason,omitempty"`
}

type SetEstimate struct {
	Version int64 `json:"version"`
	Clear   bool  `json:"clear,omitempty"`
	domain.Estimate
}

func setEstimate(i *db.Issue, e *domain.Estimate) {
	if e == nil {
		i.EstScope, i.EstMin, i.EstLikely, i.EstMax, i.EstConfidence, i.EstReason = nil, nil, nil, nil, nil, ""
		return
	}
	i.EstScope, i.EstMin, i.EstLikely, i.EstMax, i.EstConfidence, i.EstReason = &e.Scope, &e.Min, &e.Likely, &e.Max, &e.Confidence, e.Reason
}

func estimateOf(i db.Issue) *domain.Estimate {
	if i.EstMin == nil {
		return nil
	}
	return &domain.Estimate{Scope: *i.EstScope, Min: *i.EstMin, Likely: *i.EstLikely, Max: *i.EstMax, Confidence: *i.EstConfidence, Reason: i.EstReason}
}

func (s *Service) UnlockField(ctx context.Context, a *Actor, ref, field string) error {
	_, err := run(ctx, s, a, "unlock_field", field, func(tx *Tx) (bool, error) {
		i, _, err := tx.lock(ctx, ref, EditIssue, -1)
		if err != nil {
			return false, err
		}
		n, err := tx.Unlock(ctx, i.ID, field)
		if err != nil || n == 0 {
			return false, cmpErr(err, domain.ErrNotFound)
		}
		return true, tx.record(ctx, i, "unlocked", map[string]any{"field": field})
	})
	return err
}

func (s *Service) SetPriority(ctx context.Context, a *Actor, ref string, in SetPriority) (IssueRef, error) {
	return run(ctx, s, a, "set_priority", in, func(tx *Tx) (IssueRef, error) {
		i, x, err := tx.lock(ctx, ref, PrioritizeIssue, in.Version)
		if err != nil {
			return IssueRef{}, err
		}
		if !domain.In(domain.Priorities, in.Priority) {
			return IssueRef{}, domain.Invalid("priority", "Choose a priority from the list")
		}
		if a.fieldSource() != domain.SourceHuman && strings.TrimSpace(in.Reason) == "" {
			return IssueRef{}, domain.Invalid("reason", "Explain the choice in one sentence")
		}
		if len(in.Reason) > 2000 {
			return IssueRef{}, domain.Invalid("reason", "The text is longer than %d KB", 2)
		}
		was := i.Priority
		i.Priority = in.Priority
		if err := tx.mark(ctx, i, "priority", in.Reason, was); err != nil {
			return IssueRef{}, err
		}
		if i, err = tx.save(ctx, i); err != nil {
			return IssueRef{}, err
		}
		return s.issueRef(x.Project, i), tx.record(ctx, i, "priority", map[string]any{"from": was, "to": in.Priority, "reason": in.Reason})
	})
}

func (s *Service) SetEstimate(ctx context.Context, a *Actor, ref string, in SetEstimate) (IssueRef, error) {
	return run(ctx, s, a, "set_estimate", in, func(tx *Tx) (IssueRef, error) {
		i, x, err := tx.lock(ctx, ref, EstimateIssue, in.Version)
		if err != nil {
			return IssueRef{}, err
		}
		was := estimateOf(i)
		var next *domain.Estimate
		if !in.Clear {
			next = &in.Estimate
			if err := next.Validate(); err != nil {
				return IssueRef{}, err
			}
			if a.fieldSource() != domain.SourceHuman && strings.TrimSpace(next.Reason) == "" {
				return IssueRef{}, domain.Invalid("reason", "Explain the choice in one sentence")
			}
		}
		setEstimate(&i, next)
		if err := tx.mark(ctx, i, "estimate", in.Reason, string(raw(was))); err != nil {
			return IssueRef{}, err
		}
		if i, err = tx.save(ctx, i); err != nil {
			return IssueRef{}, err
		}
		return s.issueRef(x.Project, i), tx.record(ctx, i, "estimate", map[string]any{"from": was, "to": next})
	})
}
