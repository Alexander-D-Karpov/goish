package service

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
)

// PlanIdea starts a private, preview-only conversation. Reopening the same version
// reuses the thread, including any clarification the owner already gave.
func (s *Service) PlanIdea(ctx context.Context, a *Actor, id uuid.UUID, version int64) (uuid.UUID, error) {
	if err := s.mayChat(a); err != nil {
		return uuid.Nil, err
	}
	var thread uuid.UUID
	err := s.tx(ctx, a, func(tx *Tx) error {
		i, err := tx.lockIdea(ctx, id, version)
		if err != nil {
			return err
		}
		if i.DeletedAt != nil || i.State == "done" || i.State == "archived" {
			return domain.ErrNotFound
		}
		prior, err := tx.PlanForIdea(ctx, &id, i.Version, a.User.ID)
		if err == nil {
			thread = prior.ID
			return nil
		}
		if !missing(err) {
			return err
		}
		t, err := tx.AddIdeaPlan(ctx, a.User.ID, domain.Shorten(i.Title, 80), &id, i.Version)
		if err != nil {
			return err
		}
		thread = t.ID
		text := i.Title
		if i.ProjectID != nil {
			if x, e := tx.require(ctx, *i.ProjectID, ReadProject); e == nil {
				text = "[" + x.Project.Key + "] " + text
			}
		}
		if i.Body != "" {
			text += "\n\n" + domain.Shorten(i.Body, 4000)
		}
		_, err = tx.queueChat(ctx, t.ID, text)
		return err
	})
	return thread, err
}

// ApplyIdeaPlan publishes only the most recent reviewed plan, atomically across
// projects. The owner sees every action before any issues are created.
func (s *Service) ApplyIdeaPlan(ctx context.Context, a *Actor, thread, message uuid.UUID, public bool) error {
	if err := s.mayChat(a); err != nil {
		return err
	}
	return s.tx(ctx, chatActor(*a.User), func(tx *Tx) error {
		t, err := tx.LockThread(ctx, thread, a.User.ID)
		if err != nil {
			return err
		}
		if t.IdeaID == nil || t.IdeaVersion == 0 {
			return domain.ErrNotFound
		}
		latest, err := tx.LatestReply(ctx, thread)
		if err != nil {
			return err
		}
		if latest != message {
			return domain.ErrStale
		}
		row, err := tx.LockMessage(ctx, message)
		if err != nil {
			return err
		}
		m := chatMessage(row)
		if m.State != "done" || len(m.Actions) == 0 {
			return domain.ErrInvalid
		}
		if m.Actions[0].State == "done" {
			return nil
		}
		i, err := tx.lockIdea(ctx, *t.IdeaID, t.IdeaVersion)
		if err != nil {
			return err
		}
		if i.DeletedAt != nil || i.State == "done" || i.State == "archived" {
			return domain.ErrNotFound
		}
		if _, err = tx.GetConversion(ctx, i.ID); !missing(err) {
			return cmpErr(err, domain.ErrStale)
		}
		var root uuid.UUID
		kind := "issue"
		for n := range m.Actions {
			act := &m.Actions[n]
			if act.State != "offered" {
				return domain.ErrStale
			}
			refs, err := tx.planAction(ctx, *act, public)
			if err != nil {
				return err
			}
			if n == 0 {
				root = refs[0].ID
				if act.Kind == "create_tree" {
					kind = "tree"
				}
			}
			act.State, act.Result = "done", refs[0].Key
			for _, r := range refs[1:] {
				act.Children = append(act.Children, r.Key)
			}
		}
		if err = tx.AddConversion(ctx, i.ID, kind, &root, nil); err != nil {
			return err
		}
		i.State = "done"
		if _, err = tx.saveIdea(ctx, i); err != nil {
			return err
		}
		return tx.SetActions(ctx, message, raw(m.Actions))
	})
}

func (tx *Tx) planAction(ctx context.Context, act ChatAction, public bool) ([]IssueRef, error) {
	x, err := tx.s.lockedProject(ctx, tx, strings.ToUpper(act.Project), EditIssue, -1)
	if err != nil {
		return nil, err
	}
	policy, err := tx.GetPolicy(ctx, x.Project.ID)
	if err != nil {
		return nil, err
	}
	if policy.Mode == "off" {
		return nil, domain.ErrForbidden
	}
	if x.Project.Visibility == "public" && !public {
		return nil, domain.ErrConfirm.WithMessage("Everyone will be able to read this. Confirm that you want to publish it")
	}
	var refs []IssueRef
	switch act.Kind {
	case "create_issue":
		if !isWork(act.Type) {
			return nil, domain.ErrInvalid
		}
		labels, err := tx.chatLabels(ctx, x, act)
		if err != nil {
			return nil, err
		}
		i, err := tx.createIssue(ctx, x, CreateIssue{Labels: labels, Type: act.Type, Title: act.Title, Body: act.Body, Priority: act.Priority, Severity: act.Severity, Estimate: act.Estimate, Group: act.Group, Checklist: act.Checklist, DueOn: act.DueOn})
		if err != nil {
			return nil, err
		}
		refs = []IssueRef{tx.s.issueRef(x.Project, i)}
	case "create_tree":
		if len(act.Tree) < 2 || act.Tree[0].Type != domain.TypeEpic {
			return nil, domain.ErrInvalid
		}
		for _, node := range act.Tree {
			if node.Existing != "" {
				return nil, domain.ErrInvalid
			}
		}
		refs, err = tx.applyTree(ctx, x, act.Tree)
		if err != nil {
			return nil, err
		}
	default:
		return nil, domain.ErrForbidden
	}
	return refs, tx.UseMemories(ctx, refs[0].ID, parseIDs(act.Decisions))
}
