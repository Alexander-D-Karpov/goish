package service

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

// Place tells an open board where one card belongs now.
type Place struct {
	Card    *Card
	Column  string
	Order   []uuid.UUID
	Total   int64
	Minutes int64
	Edit    bool
}

const placeDepth = 200

func (s *Service) Place(ctx context.Context, a *Actor, id, view, mode string, f Filter, allDone bool) (Place, error) {
	out := Place{Order: []uuid.UUID{}}
	c, err := s.Card(ctx, a, id)
	if err != nil {
		if domain.AsError(err).Status < 500 {
			return out, nil
		}
		return out, err
	}
	narrow := s.recent(allDone)
	f.State = "all"
	if view == "project" {
		x, err := s.Allowed(ctx, a, c.Project, ReadIssues)
		if err != nil {
			return out, err
		}
		out.Edit = x.Can(EditIssue)
		if c.StatusID == nil || c.Intake != domain.IntakeAccepted {
			return out, nil
		}
		out.Column = c.StatusID.String()
		f.Projects, f.Statuses, f.Groups = []string{c.Project}, []string{out.Column}, nil
		if f.Sort == "" {
			f.Sort = "manual"
		}
	} else {
		if err := s.canPlan(a, mode); err != nil {
			return out, err
		}
		if c.Group == "" {
			return out, nil
		}
		out.Column, out.Edit = c.Group, true
		f.Groups, f.Statuses, f.Sort = []string{c.Group}, nil, "personal"
		narrow = s.personalScope(mode, allDone)
	}
	if out.Order, err = s.order(ctx, a, f, narrow); err != nil {
		return out, err
	}
	n, err := s.sum(ctx, a, f, narrow)
	if err != nil {
		return out, err
	}
	out.Total, out.Minutes = n.Count, n.Minutes
	if slices.Contains(out.Order, c.ID) || out.Total > placeDepth {
		out.Card = &c
	}
	return out, nil
}

// order reads only IDs, so patching a card stays cheap on long columns.
func (s *Service) order(ctx context.Context, a *Actor, f Filter, narrow func(*query)) ([]uuid.UUID, error) {
	q := newQuery(a, ScopeIssuesRead)
	if err := f.apply(q, s.now()); err != nil {
		return nil, err
	}
	narrow(q)
	var keys []string
	for _, k := range f.order(q) {
		keys = append(keys, k.expr)
	}
	rows, _ := s.pool.Query(ctx, "select i.id"+countJoins+" where "+strings.Join(q.where, " and ")+" order by "+strings.Join(append(keys, "i.id"), ", ")+" limit "+q.arg(placeDepth), q.args...)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	return ids, translate(err)
}

// BoardKeys lists projects the person chose for the common board.
func (s *Service) BoardKeys(ctx context.Context, a *Actor) ([]string, error) {
	rows, _ := s.pool.Query(ctx, `select p.key from board_projects b join projects p on p.id = b.project_id where b.user_id = $1 and p.id in (select visible_projects($1, null)) order by p.key`, a.User.ID)
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return keys, translate(err)
}

func (s *Service) CountIssues(ctx context.Context, a *Actor, f Filter) (int64, error) {
	return s.count(ctx, a, f, nil)
}

// ProjectNumbers are the overdue and recently finished counters of an overview.
func (s *Service) ProjectNumbers(ctx context.Context, x Access) (overdue, done int64, err error) {
	err = s.pool.QueryRow(ctx, `select count(*) filter (where closed_at is null and due_on < (now() at time zone $2)::date), count(*) filter (where closed_at > now() - interval '14 days')
		from issues where project_id = $1 and intake = 'accepted' and hidden_at is null`, x.Project.ID, x.Project.Tz).Scan(&overdue, &done)
	return overdue, done, translate(err)
}

func (s *Service) Bans(ctx context.Context, a *Actor, key string) ([]db.ListBansRow, error) {
	x, err := s.Allowed(ctx, a, key, ManageMembers)
	if err != nil {
		return nil, err
	}
	l, err := s.q.ListBans(ctx, x.Project.ID)
	return l, translate(err)
}
