package service

import (
	"context"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

func (s *Service) Members(ctx context.Context, a *Actor, key string) ([]db.ListMembersRow, error) {
	x, err := s.Allowed(ctx, a, key, ReadProject)
	if err != nil {
		return nil, err
	}
	if !x.Member {
		return nil, domain.ErrForbidden
	}
	m, err := s.q.ListMembers(ctx, x.Project.ID)
	return m, translate(err)
}

// mayGrant applies the matrix: maintainers handle reporters and members, only the owner handles maintainers.
func mayGrant(x Access, role domain.Role) bool {
	return x.Role == domain.RoleOwner || (x.Role == domain.RoleMaintainer && role < domain.RoleMaintainer)
}

func parseMemberRole(role string) (domain.Role, error) {
	r := domain.ParseRole(role)
	if r < domain.RoleReporter || r > domain.RoleMaintainer {
		return r, domain.Invalid("role", "Choose reporter, member or maintainer")
	}
	return r, nil
}

func (s *Service) AddMember(ctx context.Context, a *Actor, key, login, role string) error {
	return s.changeMember(ctx, a, key, func(ctx context.Context, tx *Tx, x Access) (db.User, string, error) {
		u, err := tx.GetUserByLogin(ctx, login)
		if err != nil {
			return u, "", domain.Invalid("login", "There is no account with this name")
		}
		return u, role, nil
	})
}

func (s *Service) SetMember(ctx context.Context, a *Actor, key string, user uuid.UUID, role string) error {
	return s.changeMember(ctx, a, key, func(ctx context.Context, tx *Tx, x Access) (db.User, string, error) {
		u, err := tx.GetUser(ctx, user)
		return u, role, err
	})
}

func (s *Service) changeMember(ctx context.Context, a *Actor, key string, pick func(context.Context, *Tx, Access) (db.User, string, error)) error {
	_, err := run(ctx, s, a, "change_member", key, func(tx *Tx) (bool, error) {
		if err := a.interactive(false); err != nil {
			return false, err
		}
		x, err := s.lockedProject(ctx, tx, key, ManageMembers, -1)
		if err != nil {
			return false, err
		}
		u, role, err := pick(ctx, tx, x)
		if err != nil {
			return false, err
		}
		old, err := tx.ProjectRole(ctx, x.Project.ID, u.ID)
		if err != nil {
			return false, err
		}
		was, next := domain.ParseRole(old), domain.RoleNone
		if role != "" {
			if next, err = parseMemberRole(role); err != nil {
				return false, err
			}
		}
		if was == domain.RoleOwner || u.ID == a.User.ID || !mayGrant(x, was) || !mayGrant(x, next) {
			return false, domain.ErrForbidden
		}
		if next == domain.RoleNone {
			if _, err := tx.Queries.DeleteMember(ctx, x.Project.ID, u.ID); err != nil {
				return false, err
			}
			if err := tx.dropDelegations(ctx, x.Project.ID, u.ID); err != nil {
				return false, err
			}
		} else if err := tx.UpsertMember(ctx, x.Project.ID, u.ID, next.String()); err != nil {
			return false, err
		}
		if next < domain.RoleMember && was >= domain.RoleMember {
			if err := tx.unassign(ctx, x.Project, u.ID); err != nil {
				return false, err
			}
		}
		if err := tx.audit(ctx, "member.role", key, &x.Project.ID, map[string]any{"user": u.Login, "from": old, "to": role}); err != nil {
			return false, err
		}
		_, err = tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "access", ProjectID: &x.Project.ID, UserID: &u.ID, ActorID: a.ID(), Data: raw(map[string]any{})})
		return true, err
	})
	return err
}

func (s *Service) RemoveMember(ctx context.Context, a *Actor, key string, user uuid.UUID) error {
	if a.User != nil && a.User.ID == user {
		return s.leave(ctx, a, key)
	}
	return s.SetMember(ctx, a, key, user, "")
}

func (s *Service) leave(ctx context.Context, a *Actor, key string) error {
	_, err := run(ctx, s, a, "leave_project", key, func(tx *Tx) (bool, error) {
		x, err := s.lockedProject(ctx, tx, key, ReadProject, -1)
		if err != nil {
			return false, err
		}
		if x.Role == domain.RoleOwner {
			return false, domain.Conflict("owner_cannot_leave", "Transfer the project before you leave it")
		}
		if _, err := tx.Queries.DeleteMember(ctx, x.Project.ID, a.User.ID); err != nil {
			return false, err
		}
		if err := tx.dropDelegations(ctx, x.Project.ID, a.User.ID); err != nil {
			return false, err
		}
		return true, tx.unassign(ctx, x.Project, a.User.ID)
	})
	return err
}

func (tx *Tx) dropDelegations(ctx context.Context, project, user uuid.UUID) error {
	if err := tx.DropTokenProject(ctx, user, project); err != nil {
		return err
	}
	return tx.DropGrantProject(ctx, user, project)
}

func (tx *Tx) unassign(ctx context.Context, p db.Project, user uuid.UUID) error {
	issues, err := tx.UnassignMember(ctx, p.ID, &user)
	if err != nil || len(issues) == 0 {
		return err
	}
	for _, i := range issues {
		if err := tx.record(ctx, i, "assignee", map[string]any{"to": nil}); err != nil {
			return err
		}
	}
	team, err := tx.Triagers(ctx, p.ID)
	if err != nil {
		return err
	}
	return tx.notify(ctx, "unassigned", team, &issues[0], map[string]any{"count": len(issues), "project": p.Key})
}

func (s *Service) Ban(ctx context.Context, a *Actor, key, login, reason string, banned bool) error {
	_, err := run(ctx, s, a, "ban_user", []any{login, reason, banned}, func(tx *Tx) (bool, error) {
		x, err := s.lockedProject(ctx, tx, key, Triage, -1)
		if err != nil {
			return false, err
		}
		u, err := tx.GetUserByLogin(ctx, login)
		if err != nil {
			return false, domain.Invalid("login", "There is no account with this name")
		}
		if !banned {
			_, err := tx.DeleteBan(ctx, x.Project.ID, u.ID)
			return true, err
		}
		role, err := tx.ProjectRole(ctx, x.Project.ID, u.ID)
		if err != nil || domain.ParseRole(role) == domain.RoleOwner || u.ID == a.User.ID || !mayGrant(x, domain.ParseRole(role)) {
			return false, domain.ErrForbidden
		}
		if err := tx.AddBan(ctx, x.Project.ID, u.ID, reason); err != nil {
			return false, err
		}
		if _, err := tx.Queries.DeleteMember(ctx, x.Project.ID, u.ID); err != nil {
			return false, err
		}
		if err := tx.dropDelegations(ctx, x.Project.ID, u.ID); err != nil {
			return false, err
		}
		if err := tx.unassign(ctx, x.Project, u.ID); err != nil {
			return false, err
		}
		return true, tx.audit(ctx, "member.ban", key, &x.Project.ID, map[string]any{"user": login, "reason": reason})
	})
	return err
}
