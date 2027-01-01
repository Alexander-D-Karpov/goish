package service

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type AddComment struct {
	Body  string      `json:"body"`
	Files []uuid.UUID `json:"files,omitempty"`
}

type CommentRef struct {
	ID        uuid.UUID `json:"id"`
	Issue     string    `json:"issue"`
	Version   int64     `json:"version"`
	ProjectID uuid.UUID `json:"project_id"`
}

func (tx *Tx) comment(ctx context.Context, x Access, i db.Issue, in AddComment, kind string) (db.Comment, error) {
	body, err := domain.Text("body", strings.TrimSpace(in.Body), commentLimit)
	if err != nil {
		return db.Comment{}, err
	}
	if body == "" && len(in.Files) == 0 {
		return db.Comment{}, domain.Invalid("body", "Write a comment")
	}
	c, err := tx.Queries.AddComment(ctx, i.ID, tx.actor.User.ID, body, kind, tx.actor.Client)
	if err != nil {
		return c, err
	}
	if err := tx.attach(ctx, in.Files, nil, &c.ID, nil); err != nil {
		return c, err
	}
	mentioned, err := tx.syncRefs(ctx, x, i, &c.ID, body)
	if err != nil {
		return c, err
	}
	if err := tx.Subscribe(ctx, tx.actor.User.ID, i.ID); err != nil {
		return c, err
	}
	event := "comment"
	if kind == "comment" && i.Intake == domain.IntakePending && i.AuthorID == tx.actor.User.ID {
		if i.NeedsReply {
			i.NeedsReply, i.RepliedAt, event = false, ptr(tx.s.now()), "reply"
		}
		if i, err = tx.save(ctx, i); err != nil {
			return c, err
		}
		if err := tx.reanalyse(ctx, i, false); err != nil {
			return c, err
		}
	} else if err := tx.TouchActivity(ctx, i.ID); err != nil {
		return c, err
	}
	if kind == "question" {
		event = "question"
	}
	return c, tx.record(ctx, i, event, map[string]any{"comment": c.ID, "mentioned": mentioned})
}

func (s *Service) EditComment(ctx context.Context, a *Actor, id uuid.UUID, version int64, body string) (CommentRef, error) {
	return run(ctx, s, a, "edit_comment", body, func(tx *Tx) (CommentRef, error) {
		c, err := tx.GetComment(ctx, id)
		if err != nil {
			return CommentRef{}, err
		}
		i, x, err := tx.open(ctx, c.IssueID.String(), Comment)
		if err != nil {
			return CommentRef{}, err
		}
		if c.AuthorID != a.User.ID || c.HiddenAt != nil {
			return CommentRef{}, domain.ErrForbidden
		}
		if c.Version != version {
			return CommentRef{}, stale(version, c.Version)
		}
		if body, err = domain.Text("body", strings.TrimSpace(body), commentLimit); err != nil || body == "" {
			return CommentRef{}, cmpErr(err, domain.Invalid("body", "Write a comment"))
		}
		if err := tx.AddRevision(ctx, nil, &c.ID, &a.User.ID, "", c.Body); err != nil {
			return CommentRef{}, err
		}
		if c, err = tx.Queries.EditComment(ctx, id, version, body); err != nil {
			return CommentRef{}, err
		}
		if _, err := tx.syncRefs(ctx, x, i, &c.ID, body); err != nil {
			return CommentRef{}, err
		}
		return CommentRef{ID: c.ID, Issue: s.issueRef(x.Project, i).Key, Version: c.Version, ProjectID: x.Project.ID}, tx.record(ctx, i, "comment_edited", map[string]any{"comment": c.ID})
	})
}

func (s *Service) AddComment(ctx context.Context, a *Actor, ref string, in AddComment) (CommentRef, error) {
	return run(ctx, s, a, "add_comment", in, func(tx *Tx) (CommentRef, error) {
		i, x, err := tx.lock(ctx, ref, Comment, -1)
		if err != nil {
			return CommentRef{}, err
		}
		if !x.Member && !a.User.IsAdmin {
			n, err := tx.RecentComments(ctx, a.User.ID)
			if err != nil {
				return CommentRef{}, err
			}
			if n >= int64(s.opt.CommentLimit) {
				return CommentRef{}, domain.ErrRateLimited.With(map[string]any{"retry_after": 600})
			}
		}
		c, err := tx.comment(ctx, x, i, in, "comment")
		return CommentRef{ID: c.ID, Issue: s.issueRef(x.Project, i).Key, Version: c.Version, ProjectID: x.Project.ID}, err
	})
}
