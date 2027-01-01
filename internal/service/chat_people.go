package service

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"strings"
	"unicode"
)

type ChatPerson struct {
	ID      uuid.UUID `json:"-"`
	Project string    `json:"project"`
	Login   string    `json:"login"`
	Name    string    `json:"name,omitempty"`
	Invite  bool      `json:"needs_invite,omitempty"`
}

// The directory is project-local. Only an owner can look up a nonmember, by exact login.
func (s *Service) chatPeople(ctx context.Context, t ChatTask) ([]ChatPerson, error) {
	var ids []uuid.UUID
	for _, p := range t.Places {
		ids = append(ids, p.ID)
	}
	var logins []string
	if t.Actor.Grant == nil {
		logins = strings.FieldsFunc(strings.ToLower(t.Last), func(r rune) bool { return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_') })
	}
	return many[ChatPerson](ctx, s.pool, `select u.id,p.key as project,u.login,
 case when m.role is null and u.id<>p.owner_id then '' else u.name end as name,
 m.role is null and u.id<>p.owner_id as invite
 from projects p join users u on u.blocked_at is null
 left join members m on m.project_id=p.id and m.user_id=u.id
 where p.id=any($1) and (u.id=p.owner_id or m.role in ('member','maintainer') or
 (p.owner_id=$2 and m.role is null and lower(u.login)=any($3::text[])))
 and not exists(select 1 from project_bans b where b.project_id=p.id and b.user_id=u.id)
 order by lower(u.login)=any($3::text[]) desc,p.key,u.login limit 500`, ids, t.User.ID, logins)
}

func (t ChatTask) ResolveAssignee(a *ChatAction) error {
	a.AddMember, a.PersonID = false, nil
	name := strings.TrimSpace(a.Assignee)
	if name == "" || t.Planning {
		a.Assignee = ""
		return nil
	}
	var match *ChatPerson
	for n, p := range t.People {
		if !strings.EqualFold(p.Project, a.Project) {
			continue
		}
		if strings.EqualFold(strings.TrimPrefix(name, "@"), p.Login) {
			match = &t.People[n]
			break
		}
		if strings.EqualFold(name, p.Name) {
			if match != nil {
				return errors.New("ambiguous name, ask for @login without taking action")
			}
			match = &t.People[n]
		}
	}
	if match == nil || (match.Invite && a.Kind != "create_issue") {
		return errors.New("assignee unavailable, ask for an eligible login without taking action")
	}
	a.Assignee, a.PersonID, a.AddMember, a.Project = match.Login, &match.ID, match.Invite, match.Project
	return nil
}
func (tx *Tx) chatAssignee(ctx context.Context, x Access, act ChatAction) error {
	if act.PersonID == nil && !act.AddMember {
		return nil
	}
	u, err := tx.GetUserByLogin(ctx, act.Assignee)
	if err != nil || act.PersonID == nil || u.ID != *act.PersonID {
		return domain.Invalid("assignee", "Choose a member of this project")
	}
	if !act.AddMember {
		return nil
	}
	if tx.actor.interactive(false) != nil || x.Project.OwnerID != tx.actor.User.ID || !x.Can(ManageMembers) {
		return domain.ErrForbidden
	}
	facts, err := tx.AccessFacts(ctx, x.Project.ID, u.ID)
	if err != nil {
		return err
	}
	if facts.Banned || facts.Role == "reporter" || u.ID == x.Project.OwnerID {
		return domain.ErrForbidden
	}
	if facts.Role != "" {
		return nil
	}
	if err = tx.UpsertMember(ctx, x.Project.ID, u.ID, "member"); err != nil {
		return err
	}
	if err = tx.audit(ctx, "member.role", x.Project.Key, &x.Project.ID, map[string]any{"user": u.Login, "from": "", "to": "member"}); err != nil {
		return err
	}
	_, err = tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "access", ProjectID: &x.Project.ID, UserID: &u.ID, ActorID: tx.actor.ID(), Data: raw(map[string]any{})})
	return err
}
