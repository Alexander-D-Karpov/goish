package service

import "context"

// Pinned feeds the menu: favourite projects first, then the most recent own ones.
func (s *Service) Pinned(ctx context.Context, a *Actor) ([]ProjectView, error) {
	if a.User == nil {
		return nil, nil
	}
	type row struct {
		Key, Name, Hue string
		HasLogo        bool
		Version        int64
		Open           int64
	}
	rows, err := many[row](ctx, s.pool, `select p.key, p.name, p.hue, p.has_logo,p.version, (select count(*) from issues i where i.project_id = p.id and i.closed_at is null and i.intake = 'accepted' and i.hidden_at is null) as open
		from projects p left join favorites f on f.user_id = $1 and f.kind = 'project' and f.target_id = p.id left join members m on m.project_id = p.id and m.user_id = $1
		where p.archived_at is null and (p.owner_id = $1 or m.user_id is not null or (f.user_id is not null and p.visibility = 'public'))
		order by f.user_id is null, f.created_at, p.created_at desc limit 8`, a.User.ID)
	out := make([]ProjectView, len(rows))
	for n, r := range rows {
		out[n] = ProjectView{HasLogo: r.HasLogo, Version: r.Version, Key: r.Key, Name: r.Name, Hue: r.Hue, Open: r.Open}
	}
	return out, err
}
