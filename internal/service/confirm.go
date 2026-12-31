package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

// Proposal is a change that an agent prepared and a person has to confirm in the browser.
type Proposal struct {
	ID        uuid.UUID       `json:"confirmation_id"`
	URL       string          `json:"confirm_url" jsonschema:"open this page as the account owner to confirm"`
	Operation string          `json:"operation"`
	Client    string          `json:"-"`
	Preview   json.RawMessage `json:"preview"`
	Confirmed bool            `json:"confirmed"`
	Used      bool            `json:"used"`
	ExpiresAt time.Time       `json:"expires_at"`
}

func (s *Service) proposal(c db.Confirmation) Proposal {
	return Proposal{c.ID, s.opt.BaseURL + "/confirm/" + c.ID.String(), c.Operation, c.Client, c.Preview, c.ConfirmedAt != nil, c.UsedAt != nil, c.ExpiresAt}
}

func (s *Service) propose(ctx context.Context, a *Actor, operation string, params, preview any) (Proposal, error) {
	c, err := s.q.AddConfirmation(ctx, a.User.ID, a.subject(), operation, raw(params), raw(preview))
	return s.proposal(c), translate(err)
}

func (s *Service) Proposal(ctx context.Context, a *Actor, id uuid.UUID) (Proposal, error) {
	if err := a.interactive(false); err != nil {
		return Proposal{}, err
	}
	c, err := s.q.GetConfirmation(ctx, id, a.User.ID)
	return s.proposal(c), translate(err)
}

func (s *Service) Confirm(ctx context.Context, a *Actor, id uuid.UUID) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	n, err := s.q.Confirm(ctx, id, a.User.ID)
	if err != nil {
		return translate(err)
	}
	if n == 0 {
		return domain.Conflict("expired", "This confirmation has expired, ask the agent to prepare the change again")
	}
	return nil
}

type ideaParams struct {
	Idea uuid.UUID   `json:"idea"`
	In   ConvertIdea `json:"in"`
}

type treeParams struct {
	Root  string     `json:"root"`
	Items []TreeNode `json:"items"`
}

func (s *Service) ProposeConversion(ctx context.Context, a *Actor, id uuid.UUID, in ConvertIdea) (Proposal, error) {
	preview, err := s.PreviewConversion(ctx, a, id, in)
	if err != nil {
		return Proposal{}, err
	}
	i, err := s.Idea(ctx, a, id)
	if err != nil {
		return Proposal{}, err
	}
	in.Version, in.Public = i.Version, preview.Public
	return s.propose(ctx, a, "convert_idea", ideaParams{id, in}, preview)
}

func (s *Service) ProposeProject(ctx context.Context, a *Actor, in CreateProject) (Proposal, error) {
	if err := a.personal(ScopeProjectsCreate); err != nil {
		return Proposal{}, err
	}
	if !a.User.CanCreate && !a.User.IsAdmin {
		return Proposal{}, domain.ErrForbidden
	}
	in.Visibility, in.PublicReports, in.PublicComments = "private", false, false
	if err := in.validate(a.User); err != nil {
		return Proposal{}, err
	}
	return s.propose(ctx, a, "create_project", in, in)
}

func (s *Service) ProposeBatch(ctx context.Context, a *Actor, in BatchChange) (Proposal, error) {
	in.Preview = true
	key := a.Key
	a.Key = uuid.Nil
	preview, err := s.Batch(ctx, a, in)
	a.Key = key
	if err != nil {
		return Proposal{}, err
	}
	in.Preview = false
	return s.propose(ctx, a, "batch", in, map[string]any{"issues": preview.Changed, "change": in})
}

func (s *Service) ProposeTree(ctx context.Context, a *Actor, root string, items []TreeNode) (Proposal, error) {
	i, x, err := s.readable(ctx, a, root, ReadIssues)
	if err != nil {
		return Proposal{}, err
	}
	for _, p := range []Perm{EditIssue, BatchIssues} {
		if err := x.check(p); err != nil {
			return Proposal{}, err
		}
	}
	if len(items) < 1 || len(items) > 50 {
		return Proposal{}, domain.Invalid("items", "A plan has from 1 to 50 items")
	}
	key := refOf(x.Project.Key, i.Number)
	return s.propose(ctx, a, "apply_decomposition", treeParams{key, items}, map[string]any{"root": key, "items": items})
}

// Execute runs exactly the confirmed parameters once and for the same client only.
func (s *Service) Execute(ctx context.Context, a *Actor, id uuid.UUID, operation string) (json.RawMessage, error) {
	if a.User == nil {
		return nil, domain.ErrUnauthorized
	}
	var out json.RawMessage
	err := s.tx(ctx, a, func(tx *Tx) error {
		c, err := tx.LockConfirmation(ctx, id, a.User.ID)
		if err != nil {
			return err
		}
		if c.Client != a.subject() || c.Operation != operation {
			return domain.ErrNotFound
		}
		if c.UsedAt != nil {
			out = c.Result
			return nil
		}
		if c.ExpiresAt.Before(s.now()) {
			return domain.Conflict("expired", "This confirmation has expired, ask the agent to prepare the change again")
		}
		if c.ConfirmedAt == nil {
			return domain.ErrConfirm.WithMessage("The account owner has not confirmed this change yet").With(map[string]any{"confirm_url": s.proposal(c).URL})
		}
		result, err := tx.execute(ctx, c)
		if err != nil {
			return err
		}
		out = raw(result)
		return tx.UseConfirmation(ctx, id, out)
	})
	return out, err
}

func (tx *Tx) execute(ctx context.Context, c db.Confirmation) (any, error) {
	switch c.Operation {
	case "convert_idea":
		p := decode[ideaParams](c.Params)
		return tx.convertIdea(ctx, p.Idea, p.In)
	case "create_project":
		return tx.createProject(ctx, decode[CreateProject](c.Params))
	case "batch":
		return tx.batch(ctx, decode[BatchChange](c.Params))
	case "apply_decomposition":
		p := decode[treeParams](c.Params)
		return tx.decompose(ctx, p.Root, p.Items)
	}
	return nil, domain.ErrNotFound
}
