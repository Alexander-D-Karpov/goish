package httpapi

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/service"
)

type List[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next_cursor"`
}

func list[T any](items []T, err error) (List[T], error) {
	if items == nil {
		items = []T{}
	}
	return List[T]{Items: items}, err
}

type Profile struct {
	ID        uuid.UUID `json:"id"`
	Login     string    `json:"login"`
	Name      string    `json:"name"`
	Email     *string   `json:"email"`
	TimeZone  string    `json:"time_zone"`
	Lang      string    `json:"lang"`
	Theme     string    `json:"theme"`
	Shortcuts bool      `json:"shortcuts"`
	Admin     bool      `json:"is_admin"`
	Create    bool      `json:"can_create_projects"`
	Muted     []string  `json:"muted_kinds"`
	Mail      []string  `json:"mail_kinds"`
	Push      []string  `json:"push_kinds"`
	Digest    bool      `json:"digest"`
}

func profile(u db.User) Profile {
	return Profile{u.ID, u.Login, u.Name, u.Email, u.Tz, u.Lang, u.Theme, u.Shortcuts, u.IsAdmin, u.CanCreate, u.MutedKinds, u.MailKinds, u.PushKinds, u.Digest}
}

type Status struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Group    string    `json:"group"`
	Hue      string    `json:"hue"`
	Position int32     `json:"position"`
	Default  bool      `json:"default"`
	Limit    *int32    `json:"wip_limit"`
	Mode     string    `json:"wip_mode"`
	Version  int64     `json:"version"`
}

func status(s db.ProjectStatus) Status {
	return Status{s.ID, s.Name, s.Grp, s.Hue, s.Position, s.IsDefault, s.WipLimit, s.WipMode, s.Version}
}

type Label struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Hue  string    `json:"hue"`
}

func label(l db.Label) Label { return Label{l.ID, l.Name, l.Hue} }

type Member struct {
	ID    uuid.UUID `json:"id"`
	Login string    `json:"login"`
	Name  string    `json:"name"`
	Role  string    `json:"role"`
	Open  int64     `json:"open_issues"`
	Since time.Time `json:"created_at"`
}

func member(m db.ListMembersRow) Member {
	return Member{m.ID, m.Login, m.Name, m.Role, m.OpenIssues, m.CreatedAt}
}

type Release struct {
	ID          uuid.UUID  `json:"id"`
	Name        string     `json:"name"`
	Goal        string     `json:"goal"`
	Description string     `json:"description"`
	Notes       string     `json:"notes"`
	PlannedOn   *time.Time `json:"planned_on"`
	ReleasedAt  *time.Time `json:"released_at"`
	State       string     `json:"state"`
	Version     int64      `json:"version"`
	Total       int64      `json:"total"`
	Done        int64      `json:"done"`
}

func release(r db.Release) Release {
	return Release{ID: r.ID, Name: r.Name, Goal: r.Goal, Description: r.Description, Notes: r.Notes, PlannedOn: r.PlannedOn, ReleasedAt: r.ReleasedAt, State: r.State, Version: r.Version}
}

type ReleaseDetail struct {
	Release
	Blockers int64          `json:"open_blockers"`
	Issues   []service.Card `json:"issues"`
	Draft    string         `json:"draft_notes"`
}

type Session struct {
	ID       uuid.UUID `json:"id"`
	Agent    string    `json:"agent"`
	Created  time.Time `json:"created_at"`
	LastSeen time.Time `json:"last_seen_at"`
}

func each[A, B any](in []A, err error, f func(A) B) (List[B], error) {
	out := make([]B, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return List[B]{Items: out}, err
}

type Notices struct {
	Items  []service.Notice `json:"items"`
	Unread int64            `json:"unread"`
	Next   string           `json:"next_cursor"`
}

type Held struct {
	ID        uuid.UUID `json:"id"`
	Project   string    `json:"project"`
	Author    string    `json:"author"`
	Text      string    `json:"text"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

type ComplaintItem struct {
	ID        uuid.UUID  `json:"id"`
	Issue     string     `json:"issue"`
	Title     string     `json:"title"`
	Comment   *uuid.UUID `json:"comment_id"`
	Author    string     `json:"author"`
	Reason    string     `json:"reason"`
	CreatedAt time.Time  `json:"created_at"`
}

type Triage struct {
	Items      []service.Card  `json:"items"`
	Held       []Held          `json:"held"`
	Complaints []ComplaintItem `json:"complaints"`
	Next       string          `json:"next_cursor"`
}

type Result struct {
	Result json.RawMessage `json:"result"`
}
