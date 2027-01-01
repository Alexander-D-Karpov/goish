package service

import (
	"context"
	"net/netip"
	"slices"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

const (
	ScopeProjectsRead   = "projects:read"
	ScopeProjectsWrite  = "projects:write"
	ScopeProjectsCreate = "projects:create"
	ScopeIssuesRead     = "issues:read"
	ScopeIssuesWrite    = "issues:write"
	ScopeIssuesMove     = "issues:move"
	ScopeIssuesClaim    = "issues:claim"
	ScopeIssuesPriority = "issues:priority"
	ScopeIssuesEstimate = "issues:estimate"
	ScopeIssuesBatch    = "issues:batch"
	ScopeCommentsWrite  = "comments:write"
	ScopeReportsWrite   = "reports:write"
	ScopeTriageRead     = "triage:read"
	ScopeTriageWrite    = "triage:write"
	ScopeReleasesWrite  = "releases:write"
	ScopeAnalysisRead   = "analysis:read"
	ScopeAnalysisRun    = "analysis:run"
	ScopeMemoryRead     = "memory:read"
	ScopeMemoryWrite    = "memory:write"
	ScopePlanRead       = "plan:read"
	ScopePlanWrite      = "plan:write"
	ScopeIdeasRead      = "ideas:read"
	ScopeIdeasWrite     = "ideas:write"
	ScopeIdeasConvert   = "ideas:convert"
	ScopeAccount        = "account"
)

var AllScopes = []string{
	ScopeProjectsRead, ScopeProjectsWrite, ScopeProjectsCreate, ScopeIssuesRead, ScopeIssuesWrite, ScopeIssuesMove, ScopeIssuesClaim,
	ScopeIssuesPriority, ScopeIssuesEstimate, ScopeIssuesBatch, ScopeCommentsWrite, ScopeReportsWrite, ScopeTriageRead, ScopeTriageWrite,
	ScopeReleasesWrite, ScopeAnalysisRead, ScopeAnalysisRun, ScopeMemoryRead, ScopeMemoryWrite, ScopePlanRead, ScopePlanWrite, ScopeIdeasRead, ScopeIdeasWrite, ScopeIdeasConvert,
}

// Grant limits a token or an OAuth client to projects and scopes.
type Grant struct {
	sessionDigest []byte
	ID            string
	All           bool
	Projects      []uuid.UUID
	Scopes        []string
	ProjectScopes map[uuid.UUID][]string
	Networks      []netip.Prefix
}

// Covers tells whether the grant lists a project.
func (g *Grant) Covers(project uuid.UUID) bool {
	return g.All || slices.Contains(g.Projects, project)
}

func (g *Grant) allows(scope string, project *uuid.UUID) bool {
	if project != nil {
		if !g.Covers(*project) {
			return false
		}
		if own, ok := g.ProjectScopes[*project]; ok {
			return slices.Contains(own, scope)
		}
	}
	return slices.Contains(g.Scopes, scope)
}

type Actor struct {
	User      *db.User
	Source    string
	Client    string
	Grant     *Grant
	Key       uuid.UUID
	Target    string
	AuthAt    time.Time
	RequestID string
	IP        string
	system    bool
}

func Guest() *Actor { return &Actor{Source: domain.SourceHuman} }

func As(u db.User, source string) *Actor { return &Actor{User: &u, Source: source, AuthAt: time.Now()} }

func (a *Actor) ID() *uuid.UUID {
	if a.User == nil {
		return nil
	}
	return &a.User.ID
}

func (a *Actor) subject() string {
	if a.Grant != nil {
		return a.User.ID.String() + "/" + a.Grant.ID
	}
	return a.User.ID.String()
}

// reach lists the projects where a token may use a scope; nil means no token restriction.
func (a *Actor) reach(scope string) []uuid.UUID {
	if a.Grant == nil || (a.Grant.All && slices.Contains(a.Grant.Scopes, scope)) {
		return nil
	}
	return slices.DeleteFunc(append([]uuid.UUID{}, a.Grant.Projects...), func(p uuid.UUID) bool { return !a.Grant.allows(scope, &p) })
}

func (a *Actor) allows(scope string, project *uuid.UUID) bool {
	return a.Grant == nil || a.Grant.allows(scope, project)
}

// Can tells whether a token carries a scope for at least one project.
func (a *Actor) Can(scope string) bool {
	return a.Grant == nil || slices.Contains(a.Grant.Scopes, scope) || len(a.reach(scope)) > 0
}

// personal guards data that belongs to the account rather than to a project.
func (a *Actor) personal(scope string) error {
	if a.User == nil {
		return domain.ErrUnauthorized
	}
	if !a.allows(scope, nil) {
		return domain.ErrForbidden
	}
	return nil
}

// interactive guards credentials and other actions that need a person in the browser.
func (a *Actor) interactive(fresh bool) error {
	if a.User == nil {
		return domain.ErrUnauthorized
	}
	if a.Grant != nil || a.Source != domain.SourceHuman {
		return domain.ErrForbidden
	}
	if fresh && time.Since(a.AuthAt) > 15*time.Minute {
		return domain.ErrStaleAuth
	}
	return nil
}

// System is the server itself on the command line, no request can become it.
func System() *Actor { return &Actor{Source: domain.SourceSystem, Client: "cli", system: true} }

func (a *Actor) admin(fresh bool) error {
	if a.system {
		return nil
	}
	if err := a.interactive(fresh); err != nil {
		return err
	}
	if !a.User.IsAdmin {
		return domain.ErrNotFound
	}
	return nil
}

type Perm struct {
	role  domain.Role
	scope string
	write bool
	block string
}

var (
	ReadProject     = Perm{role: domain.RoleGuest, scope: ScopeProjectsRead}
	ReadIssues      = Perm{role: domain.RoleGuest, scope: ScopeIssuesRead}
	Report          = Perm{role: domain.RoleReporter, scope: ScopeReportsWrite, write: true, block: "reports"}
	Comment         = Perm{role: domain.RoleReporter, scope: ScopeCommentsWrite, write: true, block: "comments"}
	EditOwn         = Perm{role: domain.RoleReporter, scope: ScopeIssuesWrite, write: true, block: "reports"}
	EditIssue       = Perm{role: domain.RoleMember, scope: ScopeIssuesWrite, write: true}
	MoveIssue       = Perm{role: domain.RoleMember, scope: ScopeIssuesMove, write: true}
	ClaimIssue      = Perm{role: domain.RoleMember, scope: ScopeIssuesClaim, write: true}
	PrioritizeIssue = Perm{role: domain.RoleMember, scope: ScopeIssuesPriority, write: true}
	EstimateIssue   = Perm{role: domain.RoleMember, scope: ScopeIssuesEstimate, write: true}
	BatchIssues     = Perm{role: domain.RoleMember, scope: ScopeIssuesBatch, write: true}
	ReadTriage      = Perm{role: domain.RoleMaintainer, scope: ScopeTriageRead}
	Triage          = Perm{role: domain.RoleMaintainer, scope: ScopeTriageWrite, write: true}
	Configure       = Perm{role: domain.RoleMaintainer, scope: ScopeProjectsWrite, write: true}
	ManageMembers   = Perm{role: domain.RoleMaintainer, scope: ScopeAccount, write: true}
	ManageReleases  = Perm{role: domain.RoleMaintainer, scope: ScopeReleasesWrite, write: true}
	Administer      = Perm{role: domain.RoleOwner, scope: ScopeAccount, write: true}
	ReadAnalysis    = Perm{role: domain.RoleGuest, scope: ScopeAnalysisRead}
	ReadMemory      = Perm{role: domain.RoleMember, scope: ScopeMemoryRead}
	WriteMemory     = Perm{role: domain.RoleMember, scope: ScopeMemoryWrite, write: true}
	ManageMemory    = Perm{role: domain.RoleMaintainer, scope: ScopeMemoryWrite, write: true}
	RunAnalysis     = Perm{role: domain.RoleMaintainer, scope: ScopeAnalysisRun, write: true}
)

type Access struct {
	Project db.Project
	Role    domain.Role
	Member  bool
	Banned  bool
	actor   *Actor
}

// Can tells pages which actions to show.
func (x Access) Can(p Perm) bool { return x.check(p) == nil }

func (x Access) check(p Perm) error {
	if x.Role < domain.RoleGuest || (x.actor.Grant != nil && !x.actor.Grant.Covers(x.Project.ID)) {
		return domain.ErrNotFound
	}
	if x.actor.User == nil && p.role > domain.RoleGuest {
		return domain.ErrUnauthorized
	}
	if !x.actor.allows(p.scope, &x.Project.ID) {
		return domain.ErrForbidden
	}
	if x.Role < p.role || (p.write && x.Banned) {
		return domain.ErrForbidden
	}
	if p.write && !x.Member && ((p.block == "reports" && !x.Project.PublicReports) || (p.block == "comments" && !x.Project.PublicComments)) {
		return domain.ErrForbidden
	}
	if p.write && x.Project.ArchivedAt != nil {
		return domain.ErrArchived
	}
	return nil
}

func resolve(a *Actor, p db.Project, role string, banned bool) Access {
	x := Access{Project: p, Banned: banned, actor: a}
	switch {
	case a.User != nil && p.OwnerID == a.User.ID:
		x.Role, x.Member = domain.RoleOwner, true
	case role != "" && !banned:
		x.Role, x.Member = domain.ParseRole(role), true
	case p.Visibility == "public" && a.User != nil:
		x.Role = domain.RoleReporter
	case p.Visibility == "public":
		x.Role = domain.RoleGuest
	}
	return x
}

// access locks the project row so role changes and archiving wait for the command.
func (tx *Tx) access(ctx context.Context, project uuid.UUID) (Access, error) {
	p, err := tx.ShareProject(ctx, project)
	if err != nil {
		return Access{}, translate(err)
	}
	tx.project = &p.ID
	var facts db.AccessFactsRow
	if tx.actor.User != nil {
		if facts, err = tx.AccessFacts(ctx, p.ID, tx.actor.User.ID); err != nil {
			return Access{}, err
		}
	}
	x := resolve(tx.actor, p, facts.Role, facts.Banned)
	if x.Role < domain.RoleGuest || (tx.actor.Grant != nil && !tx.actor.Grant.Covers(p.ID)) {
		return x, domain.ErrNotFound
	}
	return x, nil
}

func (tx *Tx) require(ctx context.Context, project uuid.UUID, p Perm) (Access, error) {
	x, err := tx.access(ctx, project)
	if err != nil {
		return x, err
	}
	return x, x.check(p)
}

// Project loads a project the actor may open.
func (s *Service) Project(ctx context.Context, a *Actor, key string) (Access, error) {
	p, err := s.q.GetProjectByKey(ctx, key)
	if err != nil {
		return Access{}, translate(err)
	}
	return s.projectAccess(ctx, a, p)
}

func (s *Service) projectAccess(ctx context.Context, a *Actor, p db.Project) (Access, error) {
	var facts db.AccessFactsRow
	if a.User != nil {
		row := s.pool.QueryRow(ctx, `select coalesce((select role from members where project_id = $1 and user_id = $2), ''),
			exists (select 1 from project_bans where project_id = $1 and user_id = $2)`, p.ID, a.User.ID)
		if err := row.Scan(&facts.Role, &facts.Banned); err != nil {
			return Access{}, translate(err)
		}
	}
	x := resolve(a, p, facts.Role, facts.Banned)
	if x.Role < domain.RoleGuest || (a.Grant != nil && !a.Grant.Covers(p.ID)) {
		return x, domain.ErrNotFound
	}
	return x, nil
}

// Allowed loads a project and checks one permission.
func (s *Service) Allowed(ctx context.Context, a *Actor, key string, p Perm) (Access, error) {
	x, err := s.Project(ctx, a, key)
	if err != nil {
		return x, err
	}
	return x, x.check(p)
}

// CanReadEvents enforces per-project token scopes on both live transports.
func (a *Actor) CanReadEvents(id uuid.UUID, kind string) bool {
	if !a.allows(ScopeIssuesRead, &id) {
		return false
	}
	switch kind {
	case "memory":
		return a.allows(ScopeMemoryRead, &id)
	case "agent":
		return a.allows(ScopeAnalysisRead, &id)
	}
	return true
}
