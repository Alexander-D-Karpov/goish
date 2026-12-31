package service

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type Invite struct {
	Role     string `json:"role"`
	Login    string `json:"login,omitempty"`
	Provider string `json:"provider,omitempty"`
	Subject  string `json:"subject,omitempty"`
}

type InviteResult struct {
	ID        uuid.UUID `json:"id"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

type InvitationView struct {
	ID        uuid.UUID `json:"id"`
	Project   string    `json:"project"`
	Name      string    `json:"name"`
	Hue       string    `json:"hue"`
	Role      string    `json:"role"`
	InvitedBy string    `json:"invited_by"`
	ExpiresAt time.Time `json:"expires_at"`
}

// OpenInvitation shows an invitation to its addressee and, with accept, joins the project.
func (s *Service) OpenInvitation(ctx context.Context, a *Actor, secret string, accept bool) (InvitationView, error) {
	var out InvitationView
	if err := a.interactive(false); err != nil {
		return out, err
	}
	err := s.tx(ctx, a, func(tx *Tx) error {
		inv, err := tx.LockInvitation(ctx, Hash(secret))
		if err != nil {
			return errInvitation
		}
		out, err = tx.invitation(ctx, inv, accept)
		return err
	})
	return out, err
}

var errInvitation = domain.ErrNotFound.WithMessage("This invitation is not valid or was already used")

// AcceptInvitation works for people who see the invitation inside the tracker.
func (s *Service) AcceptInvitation(ctx context.Context, a *Actor, id uuid.UUID) (InvitationView, error) {
	var out InvitationView
	if err := a.interactive(false); err != nil {
		return out, err
	}
	err := s.tx(ctx, a, func(tx *Tx) error {
		inv, err := tx.GetInvitation(ctx, id)
		if err != nil {
			return errInvitation
		}
		if inv, err = tx.LockInvitation(ctx, inv.SecretHash); err != nil {
			return errInvitation
		}
		out, err = tx.invitation(ctx, inv, true)
		return err
	})
	return out, err
}

func (tx *Tx) invitation(ctx context.Context, inv db.Invitation, accept bool) (InvitationView, error) {
	var out InvitationView
	a := tx.actor
	if inv.UsedAt != nil || inv.RevokedAt != nil || !inv.ExpiresAt.After(tx.s.now()) {
		return out, errInvitation
	}
	mine := inv.UserID != nil && *inv.UserID == a.User.ID
	if inv.UserID == nil {
		var err error
		if mine, err = tx.OwnsIdentity(ctx, a.User.ID, inv.Provider, inv.Subject); err != nil {
			return out, err
		}
	}
	if !mine {
		return out, errInvitation
	}
	p, err := tx.LockProject(ctx, inv.ProjectID)
	if err != nil || p.ArchivedAt != nil {
		return out, errInvitation
	}
	by, err := tx.GetUser(ctx, inv.CreatedBy)
	if err != nil {
		return out, err
	}
	out = InvitationView{ID: inv.ID, Project: p.Key, Name: p.Name, Hue: p.Hue, Role: inv.Role, InvitedBy: by.Login, ExpiresAt: inv.ExpiresAt}
	inviter, err := tx.ProjectRole(ctx, p.ID, by.ID)
	if err != nil || !mayGrant(Access{Role: domain.ParseRole(inviter)}, domain.ParseRole(inv.Role)) {
		return out, errInvitation
	}
	if !accept {
		return out, nil
	}
	if err := tx.UseInvitation(ctx, inv.ID); err != nil {
		return out, err
	}
	current, err := tx.ProjectRole(ctx, p.ID, a.User.ID)
	if err != nil || (current != "" && domain.ParseRole(current) >= domain.ParseRole(inv.Role)) {
		return out, err
	}
	if _, err := tx.DeleteBan(ctx, p.ID, a.User.ID); err != nil {
		return out, err
	}
	if err := tx.UpsertMember(ctx, p.ID, a.User.ID, inv.Role); err != nil {
		return out, err
	}
	return out, tx.audit(ctx, "invitation.accept", p.Key, &p.ID, map[string]any{"role": inv.Role})
}

// MyInvitations lists invitations addressed to the reader's account.
func (s *Service) MyInvitations(ctx context.Context, a *Actor) ([]InvitationView, error) {
	if err := a.interactive(false); err != nil {
		return nil, err
	}
	return many[InvitationView](ctx, s.pool, `select i.id, p.key as project, p.name, p.hue, i.role, u.login as invited_by, i.expires_at from invitations i join projects p on p.id = i.project_id join users u on u.id = i.created_by
		where i.used_at is null and i.revoked_at is null and i.expires_at > now() and p.archived_at is null and (i.user_id = $1 or exists (select 1 from identities d where d.user_id = $1 and d.provider = i.provider and d.subject = i.subject)) order by i.created_at desc`, a.User.ID)
}

// Invitations lists what is still open in a project.
func (s *Service) Invitations(ctx context.Context, a *Actor, key string) ([]db.ListInvitationsRow, error) {
	x, err := s.Allowed(ctx, a, key, ManageMembers)
	if err != nil {
		return nil, err
	}
	l, err := s.q.ListInvitations(ctx, x.Project.ID)
	return l, translate(err)
}

func (s *Service) RevokeInvitation(ctx context.Context, a *Actor, id uuid.UUID) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		inv, err := tx.GetInvitation(ctx, id)
		if err != nil {
			return err
		}
		x, err := tx.require(ctx, inv.ProjectID, ManageMembers)
		if err != nil {
			return err
		}
		if !mayGrant(x, domain.ParseRole(inv.Role)) {
			return domain.ErrForbidden
		}
		if n, err := tx.Queries.RevokeInvitation(ctx, id); err != nil || n == 0 {
			return cmpErr(err, domain.ErrNotFound)
		}
		return tx.audit(ctx, "invitation.revoke", x.Project.Key, &x.Project.ID, nil)
	})
}

func (s *Service) Invite(ctx context.Context, a *Actor, key string, in Invite) (InviteResult, error) {
	var out InviteResult
	if err := a.interactive(false); err != nil {
		return out, err
	}
	err := s.tx(ctx, a, func(tx *Tx) error {
		x, err := s.lockedProject(ctx, tx, key, ManageMembers, -1)
		if err != nil {
			return err
		}
		role, err := parseMemberRole(in.Role)
		if err != nil {
			return err
		}
		if !mayGrant(x, role) {
			return domain.ErrForbidden
		}
		arg := db.CreateInvitationParams{ProjectID: x.Project.ID, Role: in.Role, Provider: in.Provider, Subject: strings.TrimSpace(in.Subject), CreatedBy: a.User.ID, ExpiresAt: s.now().Add(72 * time.Hour)}
		if in.Login != "" {
			u, err := tx.GetUserByLogin(ctx, in.Login)
			if err != nil {
				return domain.Invalid("login", "There is no account with this name")
			}
			arg.UserID, arg.Provider, arg.Subject = &u.ID, "", ""
		} else if arg.Provider == "" || arg.Subject == "" || len(arg.Subject) > 200 {
			return domain.Invalid("subject", "Enter an account name or an external ID")
		}
		secret, hash := Secret("")
		arg.SecretHash = hash
		inv, err := tx.CreateInvitation(ctx, arg)
		if err != nil {
			return err
		}
		out = InviteResult{ID: inv.ID, URL: s.opt.BaseURL + "/invite#" + secret, ExpiresAt: inv.ExpiresAt}
		if arg.UserID != nil {
			if err := tx.notify(ctx, "invited", []uuid.UUID{*arg.UserID}, nil, map[string]any{"project": key, "name": x.Project.Name, "role": in.Role}); err != nil {
				return err
			}
		}
		return tx.audit(ctx, "invitation.create", key, &x.Project.ID, map[string]any{"role": in.Role})
	})
	return out, err
}
