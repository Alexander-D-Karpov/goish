package service

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type ItemRef struct {
	ID        uuid.UUID `json:"id"`
	Version   int64     `json:"version"`
	Done      bool      `json:"done"`
	ProjectID uuid.UUID `json:"project_id"`
}

func itemRef(c db.ChecklistItem, p uuid.UUID) ItemRef { return ItemRef{c.ID, c.Version, c.Done, p} }

func (s *Service) AddChecklist(ctx context.Context, a *Actor, ref string, lines []string) ([]ItemRef, error) {
	return run(ctx, s, a, "add_checklist", lines, func(tx *Tx) ([]ItemRef, error) {
		i, x, err := tx.open(ctx, ref, EditIssue)
		if err != nil {
			return nil, err
		}
		if err := tx.serialize(ctx, i.ID, "checklist"); err != nil {
			return nil, err
		}
		items, err := tx.Checklist(ctx, i.ID)
		if err != nil {
			return nil, err
		}
		if len(items)+len(lines) > 100 {
			return nil, domain.Invalid("text", "A checklist can have up to 100 items")
		}
		last, err := tx.LastChecklistPosition(ctx, i.ID)
		if err != nil {
			return nil, err
		}
		var out []ItemRef
		for n, line := range lines {
			c, err := tx.addItem(ctx, i, line, last+rankStep*int64(n+1), nil)
			if err != nil {
				return nil, err
			}
			out = append(out, itemRef(c, x.Project.ID))
		}
		return out, tx.record(ctx, i, "checklist", map[string]any{"added": len(lines)})
	})
}

func (tx *Tx) addItem(ctx context.Context, i db.Issue, text string, position int64, child *uuid.UUID) (db.ChecklistItem, error) {
	text = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(text), "-*•"))
	done := false
	if rest, ok := strings.CutPrefix(text, "[ ]"); ok {
		text = rest
	} else if rest, ok := strings.CutPrefix(strings.ToLower(text), "[x]"); ok {
		text, done = text[len(text)-len(rest):], true
	}
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 500 {
		return db.ChecklistItem{}, domain.Invalid("text", "Enter a text up to 500 characters")
	}
	c, err := tx.AddChecklistItem(ctx, db.AddChecklistItemParams{IssueID: i.ID, Text: text, Position: position, Source: tx.actor.fieldSource(), AuthorID: tx.actor.ID(), ChildID: child})
	if err != nil || !done {
		return c, err
	}
	return tx.saveItem(ctx, c, func(c *db.ChecklistItem) { c.Done, c.DoneBy, c.DoneAt = true, tx.actor.ID(), ptr(tx.s.now()) })
}

func (tx *Tx) saveItem(ctx context.Context, c db.ChecklistItem, change func(*db.ChecklistItem)) (db.ChecklistItem, error) {
	change(&c)
	return tx.SaveChecklistItem(ctx, db.SaveChecklistItemParams{ID: c.ID, Text: c.Text, Position: c.Position, Done: c.Done, DoneBy: c.DoneBy, DoneAt: c.DoneAt, DeletedAt: c.DeletedAt, ChildID: c.ChildID})
}

type UpdateItem struct {
	Version int64      `json:"version,omitempty"`
	Text    *string    `json:"text,omitempty"`
	Done    *bool      `json:"done,omitempty"`
	Deleted *bool      `json:"deleted,omitempty"`
	After   *uuid.UUID `json:"after,omitempty"`
	First   bool       `json:"first,omitempty"`
}

func (tx *Tx) itemPosition(ctx context.Context, issue, moving uuid.UUID, after *uuid.UUID) (int64, error) {
	items, err := tx.Checklist(ctx, issue)
	if err != nil {
		return 0, err
	}
	at := rankStep
	if after != nil {
		n := slices.IndexFunc(items, func(c db.ChecklistRow) bool { return c.ID == *after })
		if n < 0 || *after == moving {
			return 0, domain.ErrConflict
		}
		at = items[n].Position + 1
	} else if len(items) > 0 {
		at = items[0].Position
	}
	return at, tx.ShiftChecklist(ctx, issue, at)
}

func (s *Service) UpdateItem(ctx context.Context, a *Actor, id uuid.UUID, in UpdateItem) (ItemRef, error) {
	return run(ctx, s, a, "update_checklist", in, func(tx *Tx) (ItemRef, error) {
		c, err := tx.GetChecklistItem(ctx, id)
		if err != nil {
			return ItemRef{}, err
		}
		i, x, err := tx.open(ctx, c.IssueID.String(), EditIssue)
		if err != nil {
			return ItemRef{}, err
		}
		if in.After != nil || in.First {
			if err := tx.serialize(ctx, i.ID, "checklist"); err != nil {
				return ItemRef{}, err
			}
		}
		if c, err = tx.LockChecklistItem(ctx, id); err != nil {
			return ItemRef{}, err
		}
		if in.Text != nil && c.Version != in.Version {
			return ItemRef{}, stale(in.Version, c.Version)
		}
		position := c.Position
		if in.After != nil || in.First {
			if position, err = tx.itemPosition(ctx, i.ID, id, in.After); err != nil {
				return ItemRef{}, err
			}
		}
		if in.Text != nil {
			if *in.Text = strings.TrimSpace(*in.Text); *in.Text == "" || len([]rune(*in.Text)) > 500 {
				return ItemRef{}, domain.Invalid("text", "Enter a text up to 500 characters")
			}
		}
		if in.Done != nil && c.ChildID != nil {
			return ItemRef{}, domain.Conflict("linked_item", "Close the linked issue to complete this item")
		}
		before := c
		c, err = tx.saveItem(ctx, c, func(c *db.ChecklistItem) {
			set(&c.Text, in.Text)
			c.Position = position
			if in.Done != nil && *in.Done != c.Done {
				c.Done, c.DoneBy, c.DoneAt = *in.Done, nil, nil
				if c.Done {
					c.DoneBy, c.DoneAt = tx.actor.ID(), ptr(tx.s.now())
				}
			}
			if in.Deleted != nil {
				c.DeletedAt = nil
				if *in.Deleted {
					c.DeletedAt = ptr(tx.s.now())
				}
			}
		})
		if err != nil {
			return ItemRef{}, err
		}
		if before.Done == c.Done && before.Text == c.Text && (before.DeletedAt == nil) == (c.DeletedAt == nil) && before.Position == c.Position {
			return itemRef(c, x.Project.ID), nil
		}
		return itemRef(c, x.Project.ID), tx.record(ctx, i, "checklist", map[string]any{"item": c.ID, "text": c.Text, "done": c.Done, "deleted": c.DeletedAt != nil})
	})
}
