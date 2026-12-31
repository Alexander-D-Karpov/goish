package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

// MemoryKinds go from the strongest: a decision was made by a person, a fact only describes the project.
var MemoryKinds = []string{"decision", "constraint", "convention", "fact"}

const (
	memoryActive    = "active"
	memoryProposed  = "proposed"
	memoryReplaced  = "replaced"
	memoryForgotten = "forgotten"
	maxPinned       = 20
)

// Memory is one thing the project has settled, with the words it came from.
type Memory struct {
	ID         uuid.UUID  `json:"id"`
	Project    string     `json:"project"`
	Kind       string     `json:"kind"`
	State      string     `json:"state"`
	Title      string     `json:"title"`
	Body       string     `json:"body"`
	Reason     string     `json:"reason"`
	Pinned     bool       `json:"pinned"`
	Open       bool       `json:"open"`
	Source     string     `json:"source"`
	Quote      string     `json:"quote"`
	Issue      string     `json:"issue"`
	Comment    *uuid.UUID `json:"comment_id"`
	Author     string     `json:"author"`
	Replaces   *uuid.UUID `json:"replaces"`
	ReplacedBy *uuid.UUID `json:"replaced_by"`
	Uses       int64      `json:"used_in"`
	DecidedAt  time.Time  `json:"decided_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	Version    int64      `json:"version"`
}

const memorySelect = `select m.id, p.key as project, m.kind, m.state, m.title, m.body, m.reason, m.pinned, m.open, m.source, m.quote, coalesce(p.key || '-' || i.number, '') as issue, m.comment_id as comment,
	coalesce(u.login, '') as author, m.replaces, (select n.id from memories n where n.replaces = m.id and n.state <> 'forgotten' order by n.created_at desc limit 1) as replaced_by,
	(select count(*) from memory_uses x where x.memory_id = m.id) as uses, m.decided_at, m.updated_at, m.version
	from memories m join projects p on p.id = m.project_id left join issues i on i.id = m.issue_id left join users u on u.id = m.author_id`

type MemoryFilter struct {
	Search string `json:"query,omitempty"`
	Kind   string `json:"kind,omitempty" jsonschema:"decision, constraint, convention or fact"`
	State  string `json:"state,omitempty" jsonschema:"active by default, or proposed, replaced, forgotten, all"`
	Limit  int    `json:"limit,omitempty" jsonschema:"200 at most"`
}

// Memories shows what the agent knows; a search orders entries exactly as recall does.
func (s *Service) Memories(ctx context.Context, a *Actor, key string, f MemoryFilter) ([]Memory, error) {
	x, err := s.Allowed(ctx, a, key, ReadMemory)
	if err != nil {
		return nil, err
	}
	if f.State == "" {
		f.State = memoryActive
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 200
	}
	words := anyWord(f.Search)
	if words == "" && strings.TrimSpace(f.Search) != "" {
		return []Memory{}, nil
	}
	return many[Memory](ctx, s.pool, memorySelect+`, `+memoryQuery+` where m.project_id = $2 and ($3 = '' or m.kind = $3) and ($4 = 'all' or m.state = $4) and ($1 = '' or m.search @@ q.q)
		order by ts_rank(m.search, q.q) desc, m.pinned desc, m.decided_at desc, m.id limit $5`, words, x.Project.ID, f.Kind, f.State, f.Limit)
}

const memoryQuery = `(select websearch_to_tsquery('russian', $1) || websearch_to_tsquery('english', $1) || websearch_to_tsquery('simple', $1) as q) q`

// recall picks what an agent should keep in mind for a text: pinned first, then matching, then recent entries.
func (s *Service) recall(ctx context.Context, projects []uuid.UUID, text string, onlyOpen bool, limit int) ([]Memory, error) {
	if len(projects) == 0 {
		return nil, nil
	}
	return many[Memory](ctx, s.pool, memorySelect+`, `+memoryQuery+` where m.project_id = any ($2) and m.state = 'active' and (not $3 or (m.open and i.hidden_at is null and not exists (select 1 from comments c where c.id = m.comment_id and c.hidden_at is not null)))
		order by (m.pinned and cardinality($2::uuid[]) = 1) desc, ts_rank(m.search, q.q) desc, m.pinned desc, m.decided_at desc, m.id limit $4`, anyWord(text), projects, onlyOpen, limit)
}

type MemoryChange struct {
	ID      int64         `json:"id"`
	Action  string        `json:"action"`
	Source  string        `json:"source"`
	Client  string        `json:"client"`
	Actor   string        `json:"actor"`
	Before  *memoryFields `json:"before"`
	Created time.Time     `json:"created_at"`
}

type memoryFields struct {
	Kind   string `json:"kind"`
	State  string `json:"state"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	Reason string `json:"reason"`
	Pinned bool   `json:"pinned"`
	Open   bool   `json:"open"`
}

func fieldsOf(m db.LockMemoryRow) memoryFields {
	return memoryFields{m.Kind, m.State, m.Title, m.Body, m.Reason, m.Pinned, m.Open}
}

type MemoryDetail struct {
	Memory
	History []MemoryChange `json:"history"`
	Issues  []MemoryUse    `json:"issues"`
	Older   *Memory        `json:"older"`
	Newer   *Memory        `json:"newer"`
}

type MemoryUse struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Closed bool   `json:"closed"`
}

func (s *Service) memory(ctx context.Context, id uuid.UUID) (Memory, error) {
	return one[Memory](ctx, s.pool, memorySelect+` where m.id = $1`, id)
}

func (s *Service) Memory(ctx context.Context, a *Actor, id uuid.UUID) (MemoryDetail, Access, error) {
	var d MemoryDetail
	m, err := s.memory(ctx, id)
	if err != nil {
		return d, Access{}, err
	}
	x, err := s.Allowed(ctx, a, m.Project, ReadMemory)
	if err != nil {
		return d, x, err
	}
	d.Memory, d.History = m, []MemoryChange{}
	rows, err := s.q.MemoryRevisions(ctx, id)
	if err != nil {
		return d, x, translate(err)
	}
	for _, r := range rows {
		c := MemoryChange{r.ID, r.Action, r.Source, r.Client, r.Login, nil, r.CreatedAt}
		if len(r.Before) > 0 {
			c.Before = ptr(decode[memoryFields](r.Before))
		}
		d.History = append(d.History, c)
	}
	if d.Issues, err = many[MemoryUse](ctx, s.pool, `select p.key || '-' || i.number as key, i.title, i.closed_at is not null as closed from memory_uses u join issues i on i.id = u.issue_id join projects p on p.id = i.project_id
		where u.memory_id = $1 and i.hidden_at is null order by u.created_at desc limit 50`, id); err != nil {
		return d, x, err
	}
	for id, to := range map[*uuid.UUID]**Memory{m.Replaces: &d.Older, m.ReplacedBy: &d.Newer} {
		if id != nil {
			if other, err := s.memory(ctx, *id); err == nil {
				*to = &other
			}
		}
	}
	return d, x, nil
}

type Remember struct {
	Kind     string     `json:"kind,omitempty" jsonschema:"decision, constraint, convention or fact"`
	Title    string     `json:"title" jsonschema:"one complete statement, for example: Files are stored on the local disk, not in S3"`
	Body     string     `json:"body,omitempty" jsonschema:"details that change how work is done"`
	Reason   string     `json:"reason,omitempty" jsonschema:"why it was decided"`
	Issue    string     `json:"issue,omitempty" jsonschema:"key of the issue where it was decided"`
	Pinned   bool       `json:"pinned,omitempty" jsonschema:"always given to the agent"`
	Open     bool       `json:"open,omitempty" jsonschema:"may be mentioned where everyone can read it"`
	Replaces *uuid.UUID `json:"replaces,omitempty" jsonschema:"id of the entry that stops being true"`
}

// Remember stores a new entry and retires the one it replaces.
func (s *Service) Remember(ctx context.Context, a *Actor, key string, in Remember) (Memory, error) {
	id, err := run(ctx, s, a, "remember", in, func(tx *Tx) (uuid.UUID, error) {
		p, err := tx.GetProjectByKey(ctx, strings.ToUpper(key))
		if err != nil {
			return uuid.Nil, err
		}
		x, err := tx.require(ctx, p.ID, WriteMemory)
		if err != nil {
			return uuid.Nil, err
		}
		if in.Open || in.Pinned {
			if err := x.check(ManageMemory); err != nil {
				return uuid.Nil, err
			}
		}
		arg := db.AddMemoryParams{ProjectID: p.ID, Kind: in.Kind, State: memoryActive, Title: in.Title, Body: in.Body, Reason: in.Reason, Pinned: in.Pinned, Open: in.Open, Source: a.Source, AuthorID: a.ID(), Replaces: in.Replaces, DecidedAt: s.now()}
		if in.Issue != "" {
			i, err := s.issueByRef(ctx, tx.Queries, in.Issue)
			if err != nil || i.ProjectID != p.ID {
				return uuid.Nil, domain.Invalid("issue", "This issue does not exist")
			}
			arg.IssueID = &i.ID
		}
		return tx.keep(ctx, arg)
	})
	if err != nil {
		return Memory{}, err
	}
	return s.memory(ctx, id)
}

func checkMemory(kind, title, body, reason *string) error {
	if *kind == "" {
		*kind = MemoryKinds[0]
	}
	if !domain.In(MemoryKinds, *kind) {
		return domain.Invalid("kind", "Choose a kind from the list")
	}
	var err error
	if *title, err = domain.Title("title", *title); err != nil {
		return err
	}
	if *body, err = domain.Text("body", strings.TrimSpace(*body), 4000); err != nil {
		return err
	}
	if *reason, err = domain.Text("reason", strings.TrimSpace(*reason), 2000); err != nil {
		return err
	}
	if domain.HasSecret(*title + "\n" + *body + "\n" + *reason) {
		return domain.Invalid("body", "Passwords and keys do not belong in the memory")
	}
	return nil
}

// keep adds an entry; a proposed one retires its predecessor only after a person approves it.
func (tx *Tx) keep(ctx context.Context, arg db.AddMemoryParams) (uuid.UUID, error) {
	if err := checkMemory(&arg.Kind, &arg.Title, &arg.Body, &arg.Reason); err != nil {
		return uuid.Nil, err
	}
	if arg.Pinned {
		if err := tx.roomForPin(ctx, arg.ProjectID); err != nil {
			return uuid.Nil, err
		}
	}
	if arg.Replaces != nil && arg.State == memoryActive {
		if err := tx.retire(ctx, arg.ProjectID, *arg.Replaces); err != nil {
			return uuid.Nil, err
		}
	}
	id, err := tx.AddMemory(ctx, arg)
	if err != nil {
		return id, err
	}
	return id, tx.noteMemory(ctx, arg.ProjectID, id, "added", nil)
}

func (tx *Tx) roomForPin(ctx context.Context, project uuid.UUID) error {
	n, err := tx.CountPinned(ctx, project)
	if err == nil && n >= maxPinned {
		return domain.Conflict("too_many", "Only %d entries can be pinned", maxPinned)
	}
	return err
}

// noteMemory keeps the previous state, so every change of the agent can be seen and taken back.
func (tx *Tx) noteMemory(ctx context.Context, project, id uuid.UUID, action string, before *memoryFields) error {
	arg := db.AddMemoryRevisionParams{MemoryID: id, Action: action, ActorID: tx.actor.ID(), Source: tx.actor.Source, Client: tx.actor.Client}
	if before != nil {
		arg.Before = raw(before)
	}
	if err := tx.AddMemoryRevision(ctx, arg); err != nil {
		return err
	}
	return tx.memoryEvent(ctx, project)
}

func (tx *Tx) memoryEvent(ctx context.Context, project uuid.UUID) error {
	_, err := tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "memory", ProjectID: &project, ActorID: tx.actor.ID(), Data: raw(map[string]any{})})
	return err
}

func (tx *Tx) saveMemory(ctx context.Context, m db.LockMemoryRow, action string, f memoryFields) error {
	if err := tx.SaveMemory(ctx, db.SaveMemoryParams{ID: m.ID, Kind: f.Kind, State: f.State, Title: f.Title, Body: f.Body, Reason: f.Reason, Pinned: f.Pinned, Open: f.Open}); err != nil {
		return err
	}
	return tx.noteMemory(ctx, m.ProjectID, m.ID, action, ptr(fieldsOf(m)))
}

func (tx *Tx) retire(ctx context.Context, project, id uuid.UUID) error {
	old, err := tx.LockMemory(ctx, id)
	if err != nil || old.ProjectID != project {
		return domain.Invalid("replaces", "This entry does not exist")
	}
	if old.State == memoryReplaced {
		return domain.Conflict("already_replaced", "This entry is already replaced")
	}
	f := fieldsOf(old)
	f.State, f.Pinned = memoryReplaced, false
	return tx.saveMemory(ctx, old, memoryReplaced, f)
}

type ReviseMemory struct {
	Version int64   `json:"version"`
	Kind    *string `json:"kind,omitempty"`
	Title   *string `json:"title,omitempty"`
	Body    *string `json:"body,omitempty"`
	Reason  *string `json:"reason,omitempty"`
	Pinned  *bool   `json:"pinned,omitempty"`
	Open    *bool   `json:"open,omitempty"`
	State   *string `json:"state,omitempty" jsonschema:"active to approve or bring back, forgotten to stop using"`
}

// lockMemory hides entries of projects the actor may not open.
func (tx *Tx) lockMemory(ctx context.Context, id uuid.UUID, p Perm) (db.LockMemoryRow, Access, error) {
	m, err := tx.LockMemory(ctx, id)
	if err != nil {
		return m, Access{}, err
	}
	x, err := tx.access(ctx, m.ProjectID)
	if err != nil {
		return m, x, err
	}
	if err := x.check(ReadMemory); err != nil {
		return m, x, domain.ErrNotFound
	}
	return m, x, x.check(p)
}

func (s *Service) ReviseMemory(ctx context.Context, a *Actor, id uuid.UUID, in ReviseMemory) (Memory, error) {
	_, err := run(ctx, s, a, "revise_memory", in, func(tx *Tx) (bool, error) {
		m, x, err := tx.lockMemory(ctx, id, WriteMemory)
		if err != nil {
			return false, err
		}
		if in.Version != m.Version {
			return false, stale(in.Version, m.Version)
		}
		if in.Pinned != nil || in.Open != nil {
			if err := x.check(ManageMemory); err != nil {
				return false, err
			}
		}
		f, action := fieldsOf(m), "edited"
		for to, v := range map[*string]*string{&f.Kind: in.Kind, &f.Title: in.Title, &f.Body: in.Body, &f.Reason: in.Reason} {
			if v != nil {
				*to = *v
			}
		}
		if err := checkMemory(&f.Kind, &f.Title, &f.Body, &f.Reason); err != nil {
			return false, err
		}
		if in.Pinned != nil {
			if *in.Pinned && !f.Pinned {
				if err := tx.roomForPin(ctx, m.ProjectID); err != nil {
					return false, err
				}
			}
			f.Pinned = *in.Pinned
		}
		if in.Open != nil {
			f.Open = *in.Open
		}
		if in.State != nil && *in.State != f.State {
			if action, err = tx.shift(ctx, m, *in.State); err != nil {
				return false, err
			}
			if f.State = *in.State; f.State == memoryForgotten {
				f.Pinned = false
			}
		}
		if f == fieldsOf(m) {
			return true, nil
		}
		return true, tx.saveMemory(ctx, m, action, f)
	})
	if err != nil {
		return Memory{}, err
	}
	return s.memory(ctx, id)
}

// shift names a change of state; approving a proposal retires what it replaces.
func (tx *Tx) shift(ctx context.Context, m db.LockMemoryRow, state string) (string, error) {
	switch {
	case state == memoryForgotten:
		return memoryForgotten, nil
	case state == memoryActive && m.State == memoryProposed:
		if m.Replaces != nil {
			if err := tx.retire(ctx, m.ProjectID, *m.Replaces); err != nil {
				return "", err
			}
		}
		return "approved", nil
	case state == memoryActive:
		return "restored", nil
	}
	return "", domain.Invalid("state", "Choose a state from the list")
}

// RevertMemory takes back the last change, whoever made it.
func (s *Service) RevertMemory(ctx context.Context, a *Actor, id uuid.UUID) error {
	_, err := run(ctx, s, a, "revert_memory", id, func(tx *Tx) (bool, error) {
		m, _, err := tx.lockMemory(ctx, id, WriteMemory)
		if err != nil {
			return false, err
		}
		return true, tx.revertMemory(ctx, m)
	})
	return err
}

func (tx *Tx) revertMemory(ctx context.Context, m db.LockMemoryRow) error {
	last, err := tx.LastMemoryRevision(ctx, m.ID)
	if err != nil {
		return err
	}
	if last.Action == "returned" {
		return domain.Conflict("nothing_to_undo", "The last change is already taken back")
	}
	f := fieldsOf(m)
	if len(last.Before) > 0 {
		f = decode[memoryFields](last.Before)
	} else {
		f.State = memoryForgotten
	}
	if m.State == memoryActive && f.State != memoryActive && m.Replaces != nil {
		old, err := tx.LockMemory(ctx, *m.Replaces)
		if err == nil && old.State == memoryReplaced {
			before := fieldsOf(old)
			before.State = memoryActive
			err = tx.saveMemory(ctx, old, "restored", before)
		}
		if err != nil && !missing(err) {
			return err
		}
	}
	f.Pinned = f.Pinned && f.State == memoryActive
	return tx.saveMemory(ctx, m, "returned", f)
}

// EraseMemory deletes an entry with its history, for things that should never have been written down.
func (s *Service) EraseMemory(ctx context.Context, a *Actor, id uuid.UUID) error {
	_, err := run(ctx, s, a, "erase_memory", id, func(tx *Tx) (bool, error) {
		m, x, err := tx.lockMemory(ctx, id, ManageMemory)
		if err != nil {
			return false, err
		}
		if err := tx.EraseMemory(ctx, id); err != nil {
			return false, err
		}
		if err := tx.memoryEvent(ctx, m.ProjectID); err != nil {
			return false, err
		}
		return true, tx.audit(ctx, "memory.erase", x.Project.Key, &m.ProjectID, nil)
	})
	return err
}

type MemoryNumbers struct {
	Mode      string     `json:"mode"`
	Active    int64      `json:"active"`
	Proposed  int64      `json:"proposed"`
	Replaced  int64      `json:"replaced"`
	Forgotten int64      `json:"forgotten"`
	ReadAt    *time.Time `json:"read_up_to"`
	RunAt     *time.Time `json:"last_run_at"`
	RunItems  int32      `json:"last_run_texts"`
	RunSaved  int32      `json:"last_run_saved"`
	RunError  string     `json:"last_run_error"`
}

func (s *Service) MemoryNumbers(ctx context.Context, a *Actor, key string) (MemoryNumbers, error) {
	var n MemoryNumbers
	x, err := s.Allowed(ctx, a, key, ReadMemory)
	if err != nil {
		return n, err
	}
	c, err := s.q.MemoryNumbers(ctx, x.Project.ID)
	if err != nil {
		return n, translate(err)
	}
	n.Active, n.Proposed, n.Replaced, n.Forgotten, n.Mode = c.Active, c.Proposed, c.Replaced, c.Forgotten, "off"
	if p, err := s.q.GetPolicy(ctx, x.Project.ID); err == nil && p.Mode != "off" {
		n.Mode = p.Memory
	}
	if m, err := s.q.MemoryMark(ctx, x.Project.ID); err == nil {
		n.ReadAt = &m.ReadAt
	}
	if r, err := s.q.LastMemoryRun(ctx, &x.Project.ID); err == nil {
		n.RunAt, n.RunItems, n.RunSaved, n.RunError = &r.StartedAt, r.Items, r.Saved, r.Error
	}
	return n, nil
}

// IssueMemory shows members which decisions shaped an issue and which ones match its text.
type IssueMemory struct {
	Used    []Memory `json:"used"`
	Related []Memory `json:"related"`
}

func (s *Service) IssueMemory(ctx context.Context, a *Actor, ref string) (IssueMemory, error) {
	out := IssueMemory{Used: []Memory{}, Related: []Memory{}}
	i, x, err := s.readable(ctx, a, ref, ReadIssues)
	if err != nil {
		return out, err
	}
	if err := x.check(ReadMemory); err != nil {
		return out, err
	}
	if out.Used, err = many[Memory](ctx, s.pool, memorySelect+` join memory_uses y on y.memory_id = m.id where y.issue_id = $1 and m.state <> 'forgotten' order by m.decided_at desc limit 30`, i.ID); err != nil {
		return out, err
	}
	found, err := many[Memory](ctx, s.pool, memorySelect+`, `+memoryQuery+` where m.project_id = $2 and m.state = 'active' and m.search @@ q.q and ts_rank(m.search, q.q) > 0.1 order by ts_rank(m.search, q.q) desc, m.id limit 5`, anyWord(i.Title), x.Project.ID)
	if err != nil {
		return out, err
	}
	out.Related = slices.DeleteFunc(found, func(m Memory) bool {
		return slices.ContainsFunc(out.Used, func(u Memory) bool { return u.ID == m.ID })
	})
	return out, nil
}
