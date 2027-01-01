package service

import (
	"context"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type LinkInput struct {
	Kind   string `json:"kind" jsonschema:"related, blocks or blocked_by"`
	Target string `json:"target" jsonschema:"key of the other issue"`
	Reason string `json:"reason,omitempty"`
}

type LinkRef struct {
	ID        uuid.UUID `json:"id"`
	Kind      string    `json:"kind"`
	ProjectID uuid.UUID `json:"project_id"`
}

func (s *Service) AddLink(ctx context.Context, a *Actor, ref string, in LinkInput) (LinkRef, error) {
	return run(ctx, s, a, "add_link", in, func(tx *Tx) (LinkRef, error) {
		i, x, err := tx.open(ctx, ref, EditIssue)
		if err != nil {
			return LinkRef{}, err
		}
		other, ox, err := tx.open(ctx, in.Target, ReadIssues)
		if err != nil {
			return LinkRef{}, domain.Invalid("target", "Issue not found or not available")
		}
		if err := ox.check(EditIssue); err != nil {
			return LinkRef{}, err
		}
		tx.project = &x.Project.ID
		l, err := tx.link(ctx, i, other, in)
		return LinkRef{ID: l.ID, Kind: l.Kind, ProjectID: x.Project.ID}, err
	})
}

func (tx *Tx) link(ctx context.Context, i, other db.Issue, in LinkInput) (db.IssueLink, error) {
	var none db.IssueLink
	if i.ID == other.ID {
		return none, domain.Invalid("target", "An issue cannot link to itself")
	}
	if other.HiddenAt != nil || i.HiddenAt != nil {
		return none, domain.Invalid("target", "Issue not found or not available")
	}
	from, to, kind := i, other, in.Kind
	switch kind {
	case "related":
		if from.ID.String() > to.ID.String() {
			from, to = to, from
		}
	case "blocked_by":
		from, to, kind = other, i, "blocks"
	case "blocks":
	default:
		return none, domain.Invalid("kind", "Choose related, blocks or blocked by")
	}
	if kind == "blocks" {
		if from.ProjectID != to.ProjectID {
			return none, domain.Invalid("target", "Blocking works inside one project")
		}
		if err := tx.serialize(ctx, i.ProjectID, "links"); err != nil {
			return none, err
		}
		loop, err := tx.BlocksPath(ctx, to.ID, from.ID)
		if err != nil {
			return none, err
		}
		if loop {
			return none, domain.Conflict("cycle", "These issues would block each other")
		}
	}
	// A repeated suggestion can update the reason, but only the insert links the issues.
	id := uuid.New()
	l, err := tx.Queries.AddLink(ctx, db.AddLinkParams{ID: id, Kind: kind, FromID: from.ID, ToID: to.ID, Source: tx.actor.fieldSource(), Reason: in.Reason, CreatedBy: tx.actor.ID()})
	if err != nil || l.ID != id {
		return l, err
	}
	for _, e := range []db.Issue{i, other} {
		if err := tx.record(ctx, e, "linked", map[string]any{"kind": kind, "from": from.ID, "to": to.ID}); err != nil {
			return l, err
		}
	}
	return l, nil
}

func (s *Service) RemoveLink(ctx context.Context, a *Actor, id uuid.UUID) error {
	_, err := run(ctx, s, a, "remove_link", id, func(tx *Tx) (bool, error) {
		l, err := tx.GetLink(ctx, id)
		if err != nil {
			return false, err
		}
		from, _, err := tx.open(ctx, l.FromID.String(), EditIssue)
		if err != nil {
			return false, err
		}
		to, _, err := tx.open(ctx, l.ToID.String(), EditIssue)
		if err != nil {
			return false, err
		}
		if _, err := tx.DeleteLink(ctx, id); err != nil {
			return false, err
		}
		if l.Source == domain.SourceCodex {
			if err := tx.Dismiss(ctx, from.ID, to.ID, l.Kind); err != nil {
				return false, err
			}
			if err := tx.Dismiss(ctx, to.ID, from.ID, l.Kind); err != nil {
				return false, err
			}
		}
		for _, e := range []db.Issue{from, to} {
			if err := tx.record(ctx, e, "unlinked", map[string]any{"kind": l.Kind, "from": from.ID, "to": to.ID}); err != nil {
				return false, err
			}
		}
		return true, nil
	})
	return err
}
