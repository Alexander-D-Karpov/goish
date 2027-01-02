package service

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type ProjectView struct {
	LogoCredit      string     `json:"logo_credit,omitempty"`
	HasLogo         bool       `json:"has_logo"`
	ID              uuid.UUID  `json:"id"`
	Key             string     `json:"key"`
	Name            string     `json:"name"`
	Description     string     `json:"description"`
	Hue             string     `json:"hue"`
	Visibility      string     `json:"visibility"`
	PublicReports   bool       `json:"public_reports"`
	PublicComments  bool       `json:"public_comments"`
	SecurityContact string     `json:"security_contact"`
	TimeZone        string     `json:"time_zone"`
	Role            string     `json:"role"`
	Archived        bool       `json:"archived"`
	Version         int64      `json:"version"`
	Open            int64      `json:"open_issues"`
	Pending         *int64     `json:"on_triage,omitempty"`
	ActiveAt        *time.Time `json:"last_change_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

func projectView(x Access) ProjectView {
	p := x.Project
	return ProjectView{LogoCredit: p.LogoCredit, HasLogo: p.HasLogo, ID: p.ID, Key: p.Key, Name: p.Name, Description: p.Description, Hue: p.Hue, Visibility: p.Visibility, PublicReports: p.PublicReports,
		PublicComments: p.PublicComments, SecurityContact: p.SecurityContact, TimeZone: p.Tz, Role: x.Role.String(), Archived: p.ArchivedAt != nil, Version: p.Version, CreatedAt: p.CreatedAt}
}

type CreateProject struct {
	Key            string `json:"key" jsonschema:"1 to 12 capital letters or digits, cannot change later"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	Hue            string `json:"hue,omitempty"`
	Visibility     string `json:"visibility,omitempty" jsonschema:"private or public"`
	PublicReports  bool   `json:"public_reports,omitempty"`
	PublicComments bool   `json:"public_comments,omitempty"`
	TimeZone       string `json:"time_zone,omitempty"`
	Repository     string `json:"repository,omitempty" jsonschema:"address of a repository on GitHub or git.akarpov.ru"`
	Codex          bool   `json:"codex,omitempty" jsonschema:"prepare new issues automatically"`
}

func (in *CreateProject) validate(u *db.User) error {
	in.Key = strings.ToUpper(strings.TrimSpace(in.Key))
	in.Name = strings.TrimSpace(in.Name)
	if !domain.ValidKey(in.Key) {
		return domain.Invalid("key", "Use 1 to 12 letters or digits, starting with a letter")
	}
	if in.Visibility == "" {
		in.Visibility = "private"
	}
	if in.TimeZone == "" {
		in.TimeZone = u.Tz
	}
	if in.Hue == "" {
		hue := 0
		for _, ch := range in.Key {
			hue += int(ch)
		}
		in.Hue = domain.Hues[hue%(len(domain.Hues)-1)]
	}
	return validateProject(in.Name, in.Description, in.Hue, in.Visibility, in.TimeZone)
}

func validateProject(name, description, hue, visibility, tz string) error {
	if n := utf8.RuneCountInString(name); n < 1 || n > 100 {
		return domain.Invalid("name", "Enter a name up to 100 characters")
	}
	if utf8.RuneCountInString(description) > 10000 {
		return domain.Invalid("description", "The description is longer than 10,000 characters")
	}
	if !domain.In(domain.Hues, hue) {
		return domain.Invalid("hue", "Choose a colour from the list")
	}
	if visibility != "private" && visibility != "public" {
		return domain.Invalid("visibility", "Choose private or public")
	}
	if _, err := time.LoadLocation(tz); err != nil || tz == "" {
		return domain.Invalid("time_zone", "Unknown time zone")
	}
	return nil
}

func (s *Service) CreateProject(ctx context.Context, a *Actor, in CreateProject) (ProjectView, error) {
	return run(ctx, s, a, "create_project", in, func(tx *Tx) (ProjectView, error) {
		if err := a.personal(ScopeProjectsCreate); err != nil {
			return ProjectView{}, err
		}
		return tx.createProject(ctx, in)
	})
}

func (tx *Tx) createProject(ctx context.Context, in CreateProject) (ProjectView, error) {
	a := tx.actor
	if !a.User.CanCreate && !a.User.IsAdmin {
		return ProjectView{}, domain.ErrForbidden.WithMessage("Ask the administrator for the right to create projects")
	}
	if err := in.validate(a.User); err != nil {
		return ProjectView{}, err
	}
	if _, err := tx.GetProjectByKey(ctx, in.Key); err == nil {
		return ProjectView{}, domain.Invalid("key", "This key is already taken")
	}
	public := in.Visibility == "public"
	p, err := tx.Queries.CreateProject(ctx, db.CreateProjectParams{Key: in.Key, Name: in.Name, Description: in.Description, Hue: in.Hue, Visibility: in.Visibility,
		PublicReports: in.PublicReports && public, PublicComments: in.PublicComments && public, Tz: in.TimeZone, OwnerID: a.User.ID})
	if err != nil {
		return ProjectView{}, err
	}
	if err := tx.applyTemplate(ctx, p.ID); err != nil {
		return ProjectView{}, err
	}
	mode := "off"
	if in.Codex {
		mode = "auto"
	}
	if _, err := tx.SavePolicy(ctx, db.SavePolicyParams{ProjectID: p.ID, Mode: mode, Directories: []string{}, DailyRuns: 60, DailyTokens: 2_000_000, Memory: "auto"}); err != nil {
		return ProjectView{}, err
	}
	if err := tx.SetBoardProjects(ctx, a.User.ID, []uuid.UUID{p.ID}); err != nil {
		return ProjectView{}, err
	}
	if in.Repository != "" {
		if _, err := tx.connectRepository(ctx, p, RepositoryInput{URL: in.Repository, Main: true}); err != nil {
			return ProjectView{}, err
		}
	}
	tx.project = &p.ID
	if err := tx.audit(ctx, "project.create", p.Key, &p.ID, nil); err != nil {
		return ProjectView{}, err
	}
	return projectView(Access{Project: p, Role: domain.RoleOwner}), tx.projectEvent(ctx, "project", p)
}

var developmentStatuses = []struct{ name, group, hue string }{
	{"Backlog", domain.GroupBacklog, "gray"}, {"To do", domain.GroupTodo, "blue"}, {"In progress", domain.GroupProgress, "amber"},
	{"Review", domain.GroupReview, "violet"}, {"Testing", domain.GroupTesting, "teal"}, {"Done", domain.GroupDone, "green"},
}

type TemplateField struct {
	Name string `json:"name"`
	Hint string `json:"hint"`
}

var developmentReports = map[string][]TemplateField{
	"bug":         {{"Steps to reproduce", "What did you do before it broke?"}, {"Expected result", ""}, {"Actual result", ""}, {"System and version", "Linux, 0.16.0"}},
	"feature":     {{"Problem", "What is hard to do today?"}, {"Desired scenario", ""}},
	"improvement": {{"Current scenario", ""}, {"Expected change", ""}},
}

func (tx *Tx) applyTemplate(ctx context.Context, project uuid.UUID) error {
	for i, st := range developmentStatuses {
		if _, err := tx.CreateStatus(ctx, db.CreateStatusParams{ProjectID: project, Name: st.name, Grp: st.group, Hue: st.hue, Position: int32(i+1) * 10, IsDefault: true, WipMode: "off"}); err != nil {
			return err
		}
	}
	for _, l := range [][2]string{{"Regression", "coral"}, {"Needs details", "amber"}, {"Documentation", "blue"}} {
		if _, err := tx.CreateLabel(ctx, project, l[0], l[1]); err != nil {
			return err
		}
	}
	for kind, fields := range developmentReports {
		if _, err := tx.SetTemplate(ctx, project, kind, raw(fields)); err != nil {
			return err
		}
	}
	return nil
}

type UpdateProject struct {
	Version         int64   `json:"version"`
	Name            *string `json:"name,omitempty"`
	Description     *string `json:"description,omitempty"`
	Hue             *string `json:"hue,omitempty"`
	PublicReports   *bool   `json:"public_reports,omitempty"`
	PublicComments  *bool   `json:"public_comments,omitempty"`
	SecurityContact *string `json:"security_contact,omitempty"`
	TimeZone        *string `json:"time_zone,omitempty"`
}

func set[T any](dst *T, v *T) {
	if v != nil {
		*dst = *v
	}
}

func (s *Service) lockedProject(ctx context.Context, tx *Tx, key string, perm Perm, version int64) (Access, error) {
	p, err := tx.GetProjectByKey(ctx, key)
	if err != nil {
		return Access{}, err
	}
	if p, err = tx.LockProject(ctx, p.ID); err != nil {
		return Access{}, err
	}
	x, err := tx.require(ctx, p.ID, perm)
	if err != nil {
		return x, err
	}
	if version >= 0 && x.Project.Version != version {
		return x, stale(version, x.Project.Version)
	}
	return x, nil
}

// stale separates a missing precondition from an outdated one.
func stale(sent, current int64) error {
	if sent == 0 {
		return domain.ErrPrecondition
	}
	return domain.ErrStale.With(map[string]any{"current_version": current})
}

func (s *Service) UpdateProject(ctx context.Context, a *Actor, key string, in UpdateProject) (ProjectView, error) {
	return run(ctx, s, a, "update_project", in, func(tx *Tx) (ProjectView, error) {
		x, err := s.lockedProject(ctx, tx, key, Configure, in.Version)
		if err != nil {
			return ProjectView{}, err
		}
		p := x.Project
		set(&p.Name, in.Name)
		set(&p.Description, in.Description)
		set(&p.Hue, in.Hue)
		set(&p.PublicReports, in.PublicReports)
		set(&p.PublicComments, in.PublicComments)
		set(&p.SecurityContact, in.SecurityContact)
		set(&p.Tz, in.TimeZone)
		if p.Visibility != "public" {
			p.PublicReports, p.PublicComments = false, false
		}
		if err := validateProject(p.Name, p.Description, p.Hue, p.Visibility, p.Tz); err != nil {
			return ProjectView{}, err
		}
		if len(p.SecurityContact) > 200 || strings.ContainsAny(p.SecurityContact, "<>\"\n") {
			return ProjectView{}, domain.Invalid("security_contact", "Use an email address or a link")
		}
		x.Project, err = tx.Queries.UpdateProject(ctx, db.UpdateProjectParams{ID: p.ID, Name: p.Name, Description: p.Description, Hue: p.Hue, PublicReports: p.PublicReports, PublicComments: p.PublicComments, SecurityContact: p.SecurityContact, Tz: p.Tz})
		if err != nil {
			return ProjectView{}, err
		}
		return projectView(x), tx.projectEvent(ctx, "project", x.Project)
	})
}

func (tx *Tx) projectEvent(ctx context.Context, kind string, p db.Project) error {
	_, err := tx.AddOutbox(ctx, db.AddOutboxParams{Kind: kind, ProjectID: &p.ID, ActorID: tx.actor.ID(), Version: p.Version, Data: raw(map[string]any{})})
	return err
}

type VisibilityPreview struct {
	Issues   int64 `json:"issues"`
	Comments int64 `json:"comments"`
	Files    int64 `json:"files"`
}

func (s *Service) VisibilityPreview(ctx context.Context, a *Actor, key string) (VisibilityPreview, error) {
	x, err := s.Allowed(ctx, a, key, Administer)
	if err != nil {
		return VisibilityPreview{}, err
	}
	t, err := s.q.ProjectTotals(ctx, x.Project.ID)
	return VisibilityPreview(t), translate(err)
}

type SetVisibility struct {
	Visibility string `json:"visibility"`
	Confirm    string `json:"confirm"`
}

func (s *Service) SetVisibility(ctx context.Context, a *Actor, key string, in SetVisibility) (ProjectView, error) {
	return run(ctx, s, a, "set_visibility", in, func(tx *Tx) (ProjectView, error) {
		if err := a.interactive(false); err != nil {
			return ProjectView{}, err
		}
		x, err := s.lockedProject(ctx, tx, key, Administer, -1)
		if err != nil {
			return ProjectView{}, err
		}
		if in.Confirm != x.Project.Key {
			return ProjectView{}, domain.Invalid("confirm", "Type the project key to confirm")
		}
		if in.Visibility != "private" && in.Visibility != "public" {
			return ProjectView{}, domain.Invalid("visibility", "Choose private or public")
		}
		if x.Project, err = tx.Queries.SetVisibility(ctx, x.Project.ID, in.Visibility); err != nil {
			return ProjectView{}, err
		}
		if err := tx.audit(ctx, "project.visibility", key, &x.Project.ID, map[string]any{"visibility": in.Visibility}); err != nil {
			return ProjectView{}, err
		}
		return projectView(x), tx.projectEvent(ctx, "access", x.Project)
	})
}

func (s *Service) Archive(ctx context.Context, a *Actor, key string, archived bool) (ProjectView, error) {
	return run(ctx, s, a, "archive_project", archived, func(tx *Tx) (ProjectView, error) {
		if err := a.interactive(false); err != nil {
			return ProjectView{}, err
		}
		perm := Administer
		perm.write = false
		x, err := s.lockedProject(ctx, tx, key, perm, -1)
		if err != nil {
			return ProjectView{}, err
		}
		var at *time.Time
		if archived {
			at = ptr(s.now())
		}
		if x.Project, err = tx.SetArchived(ctx, x.Project.ID, at); err != nil {
			return ProjectView{}, err
		}
		if err := tx.audit(ctx, "project.archive", key, &x.Project.ID, map[string]any{"archived": archived}); err != nil {
			return ProjectView{}, err
		}
		return projectView(x), tx.projectEvent(ctx, "project", x.Project)
	})
}

func (s *Service) Transfer(ctx context.Context, a *Actor, key, login string) error {
	_, err := run(ctx, s, a, "transfer_project", login, func(tx *Tx) (bool, error) {
		if err := a.interactive(true); err != nil {
			return false, err
		}
		x, err := s.lockedProject(ctx, tx, key, Administer, -1)
		if err != nil {
			return false, err
		}
		to, err := tx.GetUserByLogin(ctx, login)
		if err != nil {
			return false, domain.Invalid("login", "There is no such member")
		}
		role, err := tx.ProjectRole(ctx, x.Project.ID, to.ID)
		if err != nil || domain.ParseRole(role) < domain.RoleReporter || to.ID == a.User.ID {
			return false, domain.Invalid("login", "There is no such member")
		}
		if x.Project, err = tx.SetTransfer(ctx, x.Project.ID, &to.ID); err != nil {
			return false, err
		}
		if err := tx.notify(ctx, "transfer", []uuid.UUID{to.ID}, nil, map[string]any{"project": key, "name": x.Project.Name}); err != nil {
			return false, err
		}
		return true, tx.audit(ctx, "project.transfer_start", key, &x.Project.ID, map[string]any{"to": to.Login})
	})
	return err
}

func (s *Service) AnswerTransfer(ctx context.Context, a *Actor, key string, accept bool) error {
	_, err := run(ctx, s, a, "answer_transfer", accept, func(tx *Tx) (bool, error) {
		if err := a.interactive(accept); err != nil {
			return false, err
		}
		x, err := s.lockedProject(ctx, tx, key, ReadProject, -1)
		if err != nil {
			return false, err
		}
		p := x.Project
		if p.TransferTo == nil || (*p.TransferTo != a.User.ID && !(p.OwnerID == a.User.ID && !accept)) {
			return false, domain.ErrNotFound
		}
		if !accept {
			_, err := tx.SetTransfer(ctx, p.ID, nil)
			return true, err
		}
		if !x.Member {
			return false, domain.ErrForbidden
		}
		if _, err := tx.Queries.DeleteMember(ctx, p.ID, a.User.ID); err != nil {
			return false, err
		}
		if err := tx.UpsertMember(ctx, p.ID, p.OwnerID, "maintainer"); err != nil {
			return false, err
		}
		if p, err = tx.SetOwner(ctx, p.ID, a.User.ID); err != nil {
			return false, err
		}
		if err := tx.audit(ctx, "project.transfer", key, &p.ID, map[string]any{"to": a.User.Login}); err != nil {
			return false, err
		}
		return true, tx.projectEvent(ctx, "access", p)
	})
	return err
}

// ForceOwner is the emergency path used only by the server command line.
func (s *Service) ForceOwner(ctx context.Context, key, login, reason string) error {
	a := System()
	return s.tx(ctx, a, func(tx *Tx) error {
		p, err := tx.GetProjectByKey(ctx, key)
		if err != nil {
			return err
		}
		if p, err = tx.LockProject(ctx, p.ID); err != nil {
			return err
		}
		to, err := tx.GetUserByLogin(ctx, login)
		if err != nil {
			return err
		}
		if to.ID != p.OwnerID {
			if _, err := tx.Queries.DeleteMember(ctx, p.ID, to.ID); err != nil {
				return err
			}
			if err := tx.UpsertMember(ctx, p.ID, p.OwnerID, "maintainer"); err != nil {
				return err
			}
			if _, err := tx.SetOwner(ctx, p.ID, to.ID); err != nil {
				return err
			}
		}
		return tx.audit(ctx, "project.force_owner", key, &p.ID, map[string]any{"to": login, "reason": reason})
	})
}

type ProjectRow struct {
	db.Project
	Role     string
	Open     int64
	Pending  int64
	ActiveAt *time.Time
	Favorite bool
}

// Projects lists what the actor can open; scope is mine, public or archived.
func (s *Service) Projects(ctx context.Context, a *Actor, scope, search string) ([]ProjectView, error) {
	rows, err := many[struct {
		db.Project
		Role     string
		Open     int64
		Pending  int64
		ActiveAt *time.Time
	}](ctx, s.pool, `select p.*, case when p.owner_id = $1 then 'owner' else coalesce(m.role, case when $1::uuid is null then 'guest' else 'reporter' end) end as role,
		(select count(*) from issues i where i.project_id = p.id and i.closed_at is null and i.intake = 'accepted' and i.hidden_at is null) as open,
		(select count(*) from issues i where i.project_id = p.id and i.intake = 'pending' and i.hidden_at is null) as pending,
		(select max(i.updated_at) from issues i where i.project_id = p.id and i.hidden_at is null) as active_at
		from projects p left join members m on m.project_id = p.id and m.user_id = $1
		where p.id in (select visible_projects($1, $2::uuid[])) and ($3 = '' or p.name ilike '%' || $3 || '%' or p.key ilike $3 || '%' or p.description ilike '%' || $3 || '%')
		and case $4 when 'mine' then (p.owner_id = $1 or m.user_id is not null) and p.archived_at is null when 'public' then p.visibility = 'public' and p.archived_at is null
			when 'archived' then p.archived_at is not null and (p.owner_id = $1 or m.user_id is not null) else p.archived_at is null end
		order by (p.owner_id = $1 or m.user_id is not null) desc, active_at desc nulls last, p.key limit 200`, a.ID(), a.reach(ScopeProjectsRead), search, scope)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectView, 0, len(rows))
	for _, r := range rows {
		v := projectView(Access{Project: r.Project, Role: domain.ParseRole(r.Role)})
		v.Open, v.ActiveAt = r.Open, r.ActiveAt
		if domain.ParseRole(r.Role) >= domain.RoleMaintainer {
			v.Pending = &r.Pending
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) ProjectView(ctx context.Context, a *Actor, key string) (ProjectView, error) {
	x, err := s.Allowed(ctx, a, key, ReadProject)
	if err != nil {
		return ProjectView{}, err
	}
	v := projectView(x)
	var pending int64
	err = s.pool.QueryRow(ctx, `select count(*) filter (where closed_at is null and intake = 'accepted'), count(*) filter (where intake = 'pending') from issues where project_id = $1 and hidden_at is null`, x.Project.ID).Scan(&v.Open, &pending)
	if x.Role >= domain.RoleMaintainer {
		v.Pending = &pending
	}
	return v, translate(err)
}

func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

func (s *Service) SetBoardProjects(ctx context.Context, a *Actor, keys []string) error {
	if err := a.personal(ScopePlanWrite); err != nil {
		return err
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		if err := tx.ClearBoardProjects(ctx, a.User.ID); err != nil {
			return err
		}
		rows, _ := tx.Query(ctx, `select id from projects where key = any ($1) and id in (select visible_projects($2, $3::uuid[]))`, keys, a.User.ID, a.reach(ScopeProjectsRead))
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		return tx.Queries.SetBoardProjects(ctx, a.User.ID, ids)
	})
}

func (tx *Tx) audit(ctx context.Context, action, object string, project *uuid.UUID, data map[string]any) error {
	if data == nil {
		data = map[string]any{}
	}
	return tx.Queries.Audit(ctx, db.AuditParams{ActorID: tx.actor.ID(), Client: tx.actor.Client, Action: action, Object: object, ProjectID: project, Data: raw(data), RequestID: tx.actor.RequestID})
}

func (s *Service) SaveLogo(ctx context.Context, a *Actor, key string, version int64, png []byte) error {
	return s.tx(ctx, a, func(tx *Tx) error {
		x, err := s.lockedProject(ctx, tx, key, Configure, version)
		if err != nil {
			return err
		}
		if len(png) == 0 {
			err = tx.DeleteProjectLogo(ctx, x.Project.ID)
		} else {
			err = tx.SaveProjectLogo(ctx, x.Project.ID, png)
		}
		if err != nil {
			return err
		}
		p, err := tx.MarkProjectLogo(ctx, x.Project.ID, len(png) > 0)
		if err != nil {
			return err
		}
		return tx.projectEvent(ctx, "project", p)
	})
}
func (s *Service) Logo(ctx context.Context, a *Actor, key string) ([]byte, bool, error) {
	x, err := s.Allowed(ctx, a, key, ReadProject)
	if err != nil {
		return nil, false, err
	}
	data, err := s.q.GetProjectLogo(ctx, x.Project.ID)
	return data, x.Project.Visibility == "public", translate(err)
}
