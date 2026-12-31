package service

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

func (s *Service) Labels(ctx context.Context, a *Actor, key string) ([]db.Label, error) {
	x, err := s.Allowed(ctx, a, key, ReadProject)
	if err != nil {
		return nil, err
	}
	l, err := s.q.ListLabels(ctx, x.Project.ID)
	return l, translate(err)
}

func (s *Service) SaveLabel(ctx context.Context, a *Actor, key string, id *uuid.UUID, name, hue string) (db.Label, error) {
	return run(ctx, s, a, "save_label", []any{key, id, name, hue}, func(tx *Tx) (db.Label, error) {
		x, err := s.lockedProject(ctx, tx, key, Configure, -1)
		if err != nil {
			return db.Label{}, err
		}
		name = strings.TrimSpace(name)
		if n := utf8.RuneCountInString(name); n < 1 || n > 40 {
			return db.Label{}, domain.Invalid("name", "Enter a name up to 40 characters")
		}
		if !domain.In(domain.Hues, hue) {
			hue = "gray"
		}
		if id != nil {
			return tx.UpdateLabel(ctx, *id, x.Project.ID, name, hue)
		}
		return tx.CreateLabel(ctx, x.Project.ID, name, hue)
	})
}

func (s *Service) DeleteLabel(ctx context.Context, a *Actor, key string, id uuid.UUID) error {
	_, err := run(ctx, s, a, "delete_label", id, func(tx *Tx) (bool, error) {
		x, err := s.lockedProject(ctx, tx, key, Configure, -1)
		if err != nil {
			return false, err
		}
		n, err := tx.Queries.DeleteLabel(ctx, id, x.Project.ID)
		if n == 0 {
			err = cmpErr(err, domain.ErrNotFound)
		}
		return true, err
	})
	return err
}

func (s *Service) Statuses(ctx context.Context, a *Actor, key string) ([]db.ProjectStatus, error) {
	x, err := s.Allowed(ctx, a, key, ReadProject)
	if err != nil {
		return nil, err
	}
	st, err := s.q.ListStatuses(ctx, x.Project.ID)
	return st, translate(err)
}

type StatusInput struct {
	Name     string `json:"name"`
	Group    string `json:"group"`
	Hue      string `json:"hue,omitempty"`
	Position int32  `json:"position,omitempty"`
	Default  bool   `json:"default,omitempty"`
	Limit    *int32 `json:"wip_limit,omitempty"`
	Mode     string `json:"wip_mode,omitempty"`
	Version  int64  `json:"version,omitempty"`
}

func (in *StatusInput) validate() error {
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > 40 {
		return domain.Invalid("name", "Enter a name up to 40 characters")
	}
	if !domain.In(domain.Groups, in.Group) {
		return domain.Invalid("group", "Choose a group from the list")
	}
	if !domain.In(domain.Hues, in.Hue) {
		in.Hue = "gray"
	}
	if in.Mode == "" || in.Limit == nil || in.Group == domain.GroupDone {
		in.Mode, in.Limit = "off", nil
	}
	if !domain.In([]string{"off", "warn", "block"}, in.Mode) || (in.Limit != nil && (*in.Limit < 1 || *in.Limit > 1000)) {
		return domain.Invalid("wip_limit", "Enter a limit from 1 to 1000")
	}
	return nil
}

func (s *Service) CreateStatus(ctx context.Context, a *Actor, key string, in StatusInput) (db.ProjectStatus, error) {
	return run(ctx, s, a, "create_status", in, func(tx *Tx) (db.ProjectStatus, error) {
		x, err := s.lockedProject(ctx, tx, key, Configure, -1)
		if err != nil {
			return db.ProjectStatus{}, err
		}
		if err := in.validate(); err != nil {
			return db.ProjectStatus{}, err
		}
		all, err := tx.ListStatuses(ctx, x.Project.ID)
		if err != nil {
			return db.ProjectStatus{}, err
		}
		if len(all) >= 30 {
			return db.ProjectStatus{}, domain.Conflict("too_many", "A board can have up to 30 columns")
		}
		if in.Position == 0 {
			for _, st := range all {
				if slices.Index(domain.Groups, st.Grp) <= slices.Index(domain.Groups, in.Group) {
					in.Position = max(in.Position, st.Position+1)
				}
			}
		}
		if in.Default {
			if err := tx.ClearDefault(ctx, x.Project.ID, in.Group, uuid.Nil); err != nil {
				return db.ProjectStatus{}, err
			}
		}
		st, err := tx.Queries.CreateStatus(ctx, db.CreateStatusParams{ProjectID: x.Project.ID, Name: in.Name, Grp: in.Group, Hue: in.Hue, Position: in.Position, IsDefault: in.Default, WipLimit: in.Limit, WipMode: in.Mode})
		if err != nil {
			return st, err
		}
		return st, tx.projectEvent(ctx, "project", x.Project)
	})
}

func (s *Service) UpdateStatus(ctx context.Context, a *Actor, key string, id uuid.UUID, in StatusInput) (db.ProjectStatus, error) {
	return run(ctx, s, a, "update_status", in, func(tx *Tx) (db.ProjectStatus, error) {
		x, err := s.lockedProject(ctx, tx, key, Configure, -1)
		if err != nil {
			return db.ProjectStatus{}, err
		}
		st, err := tx.GetStatus(ctx, id)
		if err != nil || st.ProjectID != x.Project.ID {
			return st, cmpErr(err, domain.ErrNotFound)
		}
		if st.Version != in.Version {
			return st, stale(in.Version, st.Version)
		}
		if in.Group == "" {
			in.Group = st.Grp
		}
		if in.Group != st.Grp {
			return st, domain.Conflict("group_fixed", "Move the issues to another column and create a new one instead")
		}
		if err := in.validate(); err != nil {
			return st, err
		}
		if st.IsDefault && !in.Default {
			in.Default = true
		}
		if in.Default {
			if err := tx.ClearDefault(ctx, x.Project.ID, st.Grp, st.ID); err != nil {
				return st, err
			}
		}
		if in.Position == 0 {
			in.Position = st.Position
		}
		if st, err = tx.Queries.UpdateStatus(ctx, db.UpdateStatusParams{ID: id, Name: in.Name, Hue: in.Hue, Position: in.Position, IsDefault: in.Default, WipLimit: in.Limit, WipMode: in.Mode}); err != nil {
			return st, err
		}
		return st, tx.projectEvent(ctx, "project", x.Project)
	})
}

func (s *Service) DeleteStatus(ctx context.Context, a *Actor, key string, id uuid.UUID, target *uuid.UUID) error {
	_, err := run(ctx, s, a, "delete_status", []any{id, target}, func(tx *Tx) (bool, error) {
		x, err := s.lockedProject(ctx, tx, key, Configure, -1)
		if err != nil {
			return false, err
		}
		all, err := tx.ListStatuses(ctx, x.Project.ID)
		if err != nil {
			return false, err
		}
		at := slices.IndexFunc(all, func(st db.ProjectStatus) bool { return st.ID == id })
		if at < 0 {
			return false, domain.ErrNotFound
		}
		gone := all[at]
		var next *db.ProjectStatus
		for i, st := range all {
			if st.Grp == gone.Grp && st.ID != id && (next == nil || (target != nil && st.ID == *target)) {
				next = &all[i]
			}
		}
		if next == nil {
			return false, domain.Conflict("last_column", "This is the last column of its group")
		}
		ids := []uuid.UUID{gone.ID, next.ID}
		if _, err := tx.LockStatuses(ctx, ids); err != nil {
			return false, err
		}
		var total int64
		if err := tx.QueryRow(ctx, `select count(*) from issues where status_id = $1`, gone.ID).Scan(&total); err != nil {
			return false, err
		}
		if total > 0 {
			if target == nil || *target != next.ID {
				return false, domain.Invalid("target", "Choose a column of the same group for %d issues", total)
			}
			moving, err := tx.CountInStatus(ctx, &gone.ID)
			if err != nil {
				return false, err
			}
			if err := tx.checkLimit(ctx, *next, moving, false); err != nil {
				return false, err
			}
			last, err := tx.MaxRank(ctx, &next.ID)
			if err != nil {
				return false, err
			}
			first, err := tx.MinRank(ctx, &gone.ID)
			if err != nil {
				return false, err
			}
			if err := tx.ShiftStatus(ctx, &next.ID, last-first+rankStep, &gone.ID); err != nil {
				return false, err
			}
		}
		if err := tx.Queries.DeleteStatus(ctx, gone.ID); err != nil {
			return false, err
		}
		if gone.IsDefault {
			if _, err := tx.Queries.UpdateStatus(ctx, db.UpdateStatusParams{ID: next.ID, Name: next.Name, Hue: next.Hue, Position: next.Position, IsDefault: true, WipLimit: next.WipLimit, WipMode: next.WipMode}); err != nil {
				return false, err
			}
		}
		return true, tx.projectEvent(ctx, "project", x.Project)
	})
	return err
}

type ReportTemplate struct {
	Kind    string          `json:"kind"`
	Version int32           `json:"version"`
	Fields  []TemplateField `json:"fields"`
}

func (s *Service) SetTemplate(ctx context.Context, a *Actor, key, kind string, fields []TemplateField) error {
	_, err := run(ctx, s, a, "set_template", []any{kind, fields}, func(tx *Tx) (bool, error) {
		x, err := s.lockedProject(ctx, tx, key, Configure, -1)
		if err != nil {
			return false, err
		}
		if !domain.In([]string{"bug", "feature", "improvement"}, kind) || len(fields) > 10 {
			return false, domain.ErrInvalid
		}
		for _, f := range fields {
			if f.Name == "" || len(f.Name) > 200 || len(f.Hint) > 500 {
				return false, domain.Invalid("fields", "Every field needs a short name")
			}
		}
		_, err = tx.Queries.SetTemplate(ctx, x.Project.ID, kind, raw(fields))
		return true, err
	})
	return err
}
