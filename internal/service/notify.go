package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

const (
	JobPush   = "push"
	JobMail   = "mail"
	JobDigest = "digest"
)

type change struct {
	ToGroup     string      `json:"to_group"`
	Change      string      `json:"change"`
	Users       []uuid.UUID `json:"users"`
	Mentioned   []uuid.UUID `json:"mentioned"`
	Assignee    *uuid.UUID  `json:"assignee"`
	WasAssignee *uuid.UUID  `json:"was_assignee"`
	Source      string      `json:"source"`
	To          string      `json:"to"`
	Client      string      `json:"client"`
	Project     string      `json:"project,omitempty"`
	Name        string      `json:"name,omitempty"`
	Role        string      `json:"role,omitempty"`
}

func (c change) agent() bool {
	return c.Source == domain.SourceMCP || c.Source == domain.SourceCodex || (c.Source == domain.SourceHuman && c.Client == chatClient)
}

// Deliver turns stored events into notifications; repeated runs add nothing twice.
func (s *Service) Deliver(ctx context.Context) (int, error) {
	n := 0
	err := s.tx(ctx, &Actor{Source: domain.SourceSystem}, func(tx *Tx) error {
		batch, err := tx.TakeOutbox(ctx, 50)
		if err != nil {
			return err
		}
		n = len(batch)
		for _, o := range batch {
			err := tx.savepoint(ctx, func() error { return tx.deliver(ctx, o) })
			if err != nil {
				s.log.Error("event delivery failed", "event", o.ID, "kind", o.Kind, "error", err)
				if err := tx.RetryOutbox(ctx, o.ID, domain.Shorten(err.Error(), 300)); err != nil {
					return err
				}
				continue
			}
			if err := tx.DoneOutbox(ctx, o.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return n, err
}

func (tx *Tx) deliver(ctx context.Context, o db.Outbox) error {
	if o.Kind != "issue" && o.Kind != "direct" {
		return nil
	}
	c := decode[change](o.Data)
	to := map[uuid.UUID]string{}
	add := func(kind string, users ...uuid.UUID) {
		for _, u := range users {
			if _, taken := to[u]; !taken {
				to[u] = kind
			}
		}
	}
	addOne := func(kind string, u *uuid.UUID) {
		if u != nil {
			add(kind, *u)
		}
	}
	if o.Kind == "direct" {
		add(map[string]string{"complaint": "report", "child_reopened": "status", "overdue": "due"}[c.Change], c.Users...)
		for u, k := range to {
			if k == "" {
				to[u] = c.Change
			}
		}
		return tx.send(ctx, o, c, to)
	}
	i, err := tx.GetIssue(ctx, *o.IssueID)
	if err != nil {
		return err
	}
	followers, err := tx.Followers(ctx, i.ID)
	if err != nil {
		return err
	}
	team := func() ([]uuid.UUID, error) { return tx.Triagers(ctx, i.ProjectID) }
	add("mention", c.Mentioned...)
	switch c.Change {
	case "created", "assignee":
		if c.Change == "created" && c.agent() {
			addOne("agent", o.ActorID)
		}
		if !same(c.Assignee, c.WasAssignee) {
			addOne("assigned", c.Assignee)
			addOne("assigned", c.WasAssignee)
		}
	case "reported":
		users, err := team()
		if err != nil {
			return err
		}
		add("report", users...)
	case "reply":
		users, err := team()
		if err != nil {
			return err
		}
		add("reply", users...)
		add("comment", followers...)
	case "question":
		add("question", i.AuthorID)
	case "comment":
		add("comment", followers...)
	case "status":
		if c.ToGroup == domain.GroupTesting {
			addOne("status", i.AssigneeID)
			if c.agent() {
				addOne("agent", o.ActorID)
			}
		}
		add("status", append(followers, i.AuthorID)...)
	case "accepted", "rejected":
		add("decision", append(followers, i.AuthorID)...)
		addOne("assigned", c.Assignee)
	case "blocked", "unblocked":
		addOne("unblocked", c.Assignee)
	}
	return tx.send(ctx, o, c, to)
}

// send checks access again at delivery time and never notifies people about their own actions.
func (tx *Tx) send(ctx context.Context, o db.Outbox, c change, to map[uuid.UUID]string) error {
	muters := []uuid.UUID{}
	if o.IssueID != nil {
		var err error
		if muters, err = tx.Muters(ctx, *o.IssueID); err != nil {
			return err
		}
	}
	for id, kind := range to {
		if o.ActorID != nil && *o.ActorID == id {
			switch {
			case c.agent() && (c.Change == "created" || c.Change == "status" && c.ToGroup == domain.GroupTesting):
				kind = "agent"
			case c.Source == domain.SourceSystem:
			default:
				continue
			}
		}
		u, err := tx.GetUser(ctx, id)
		if err != nil {
			return err
		}
		if u.BlockedAt != nil || slices.Contains(u.MutedKinds, kind) || (slices.Contains(muters, id) && kind != "assigned" && kind != "mention") {
			continue
		}
		if o.ProjectID != nil {
			var visible bool
			if err := tx.QueryRow(ctx, `select exists (select 1 from visible_projects($1, array[$2::uuid])) and not exists (select 1 from issues where id = $3 and hidden_at is not null)`, id, o.ProjectID, o.IssueID).Scan(&visible); err != nil {
				return err
			}
			if !visible {
				continue
			}
		}
		n, err := tx.AddNotification(ctx, db.AddNotificationParams{UserID: id, EventID: o.ID, Kind: kind, IssueID: o.IssueID, IdeaID: o.IdeaID, ActorID: o.ActorID, Data: raw(map[string]any{"change": c.Change, "to": c.To, "to_group": c.ToGroup, "source": c.Source, "client": c.Client, "project": c.Project, "name": c.Name, "role": c.Role})})
		if missing(err) {
			continue
		}
		if err != nil {
			return err
		}
		if err := tx.fanOut(ctx, u, kind, n); err != nil {
			return err
		}
	}
	return nil
}

func (tx *Tx) fanOut(ctx context.Context, u db.User, kind string, n int64) error {
	key, payload := itoa(n), map[string]any{"notification": n}
	if slices.Contains(u.PushKinds, kind) {
		if err := tx.enqueue(ctx, JobPush, key, payload, 4); err != nil {
			return err
		}
	}
	if tx.s.opt.MailEnabled && u.EmailVerified && slices.Contains(u.MailKinds, kind) {
		if err := tx.enqueue(ctx, JobMail, key, payload, 6); err != nil {
			return err
		}
	}
	_, err := tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "notification", UserID: &u.ID, Data: raw(map[string]any{})})
	return err
}

type Notice struct {
	ID        int64           `json:"id"`
	Kind      string          `json:"kind"`
	Issue     string          `json:"issue,omitempty"`
	IdeaID    *uuid.UUID      `json:"idea_id,omitempty"`
	Title     string          `json:"title"`
	Hue       string          `json:"-"`
	Actor     string          `json:"actor"`
	ActorID   *uuid.UUID      `json:"-"`
	Data      json.RawMessage `json:"data"`
	Read      bool            `json:"read"`
	CreatedAt time.Time       `json:"created_at"`
}

func (n Notice) Get(name string) string { return asString(decode[map[string]any](n.Data)[name]) }

func (n Notice) Agent() bool { return n.Kind == "agent" || decode[change](n.Data).agent() }

func (s *Service) Notifications(ctx context.Context, a *Actor, before int64) ([]Notice, int64, error) {
	if err := a.personal(ScopePlanRead); err != nil {
		return nil, 0, err
	}
	rows, err := s.q.ListNotifications(ctx, a.User.ID, before)
	if err != nil {
		return nil, 0, translate(err)
	}
	out := make([]Notice, len(rows))
	for i, n := range rows {
		out[i] = Notice{n.ID, n.Kind, n.IssueKey, n.IdeaID, n.Title, n.Hue, n.ActorLogin, n.ActorID, n.Data, n.ReadAt != nil, n.CreatedAt}
	}
	unread, err := s.q.UnreadCount(ctx, a.User.ID)
	return out, unread, translate(err)
}

func (s *Service) ReadNotifications(ctx context.Context, a *Actor, upTo, one int64) error {
	if err := a.personal(ScopePlanWrite); err != nil {
		return err
	}
	if one > 0 {
		return s.ReadVisible(ctx, a, []int64{one})
	}
	return s.markNotices(ctx, a, upTo, nil)
}

// ReadVisible marks exactly the IDs observed in the foreground tab, including nonconsecutive rows.
func (s *Service) ReadVisible(ctx context.Context, a *Actor, ids []int64) error {
	if err := a.personal(ScopePlanWrite); err != nil {
		return err
	}
	if len(ids) == 0 || len(ids) > 50 {
		return domain.ErrInvalid
	}
	return s.markNotices(ctx, a, 0, ids)
}

func (s *Service) markNotices(ctx context.Context, a *Actor, upTo int64, ids []int64) error {
	return s.tx(ctx, a, func(tx *Tx) error {
		result, err := tx.Exec(ctx, `update notifications set read_at=now() where user_id=$1 and read_at is null and (id<=$2 or id=any($3::bigint[]))`, a.User.ID, upTo, ids)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		_, err = tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "notification", UserID: a.ID(), Data: raw(map[string]any{})})
		return err
	})
}

// Letter is a notification with everything a push or a mail may show to its owner.
type Letter struct {
	Notice
	User    db.User
	EventID int64
	IssueID *uuid.UUID
	Project *db.Project
	Private bool
	URL     string
	Version int64
}

func (s *Service) Letter(ctx context.Context, id int64) (Letter, error) {
	var l Letter
	var user uuid.UUID
	err := s.pool.QueryRow(ctx, `select n.user_id, n.event_id, n.issue_id from notifications n where n.id = $1`, id).Scan(&user, &l.EventID, &l.IssueID)
	if err != nil {
		return l, translate(err)
	}
	if l.User, err = s.q.GetUser(ctx, user); err != nil {
		return l, translate(err)
	}
	if l.User.BlockedAt != nil {
		return l, domain.ErrNotFound
	}
	rows, _, err := s.Notifications(ctx, As(l.User, domain.SourceSystem), id+1)
	if err != nil {
		return l, err
	}
	if len(rows) == 0 || rows[0].ID != id {
		return l, domain.ErrNotFound
	}
	l.Notice, l.URL = rows[0], s.opt.BaseURL+"/ideas"
	if l.IssueID == nil {
		return l, nil
	}
	i, err := s.q.GetIssue(ctx, *l.IssueID)
	if err != nil {
		return l, translate(err)
	}
	p, err := s.q.GetProject(ctx, i.ProjectID)
	if err != nil {
		return l, translate(err)
	}
	l.Project, l.Private, l.Version, l.URL = &p, p.Visibility != "public", i.Version, s.opt.BaseURL+"/i/"+l.Issue
	return l, nil
}

func (s *Service) PushTargets(ctx context.Context, user uuid.UUID) ([]db.PushSubscription, error) {
	p, err := s.q.ListPush(ctx, user)
	return p, translate(err)
}

func (s *Service) DropPush(ctx context.Context, endpoint string) error {
	return translate(s.q.DeletePush(ctx, endpoint))
}

// Remind emits due dates and idea reminders once per date.
func (s *Service) Remind(ctx context.Context) error {
	now := s.now()
	return s.tx(ctx, &Actor{Source: domain.SourceSystem}, func(tx *Tx) error {
		ideas, err := tx.DueIdeas(ctx, now)
		if err != nil {
			return err
		}
		for _, i := range ideas {
			if _, err := tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "direct", IdeaID: &i.ID, Data: raw(map[string]any{"change": "reminder", "users": []uuid.UUID{i.OwnerID}})}); err != nil {
				return err
			}
			if err := tx.MarkReminded(ctx, i.ID); err != nil {
				return err
			}
		}
		issues, err := tx.DueIssues(ctx, now)
		if err != nil {
			return err
		}
		for _, d := range issues {
			kind := "due"
			if d.Overdue {
				kind = "overdue"
			}
			n, err := tx.AddReminder(ctx, *d.AssigneeID, kind, d.ID, *d.DueOn)
			if err != nil {
				return err
			}
			if n > 0 {
				i, err := tx.GetIssue(ctx, d.ID)
				if err != nil {
					return err
				}
				if err := tx.notify(ctx, kind, []uuid.UUID{*d.AssigneeID}, &i, nil); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

type Digest struct {
	User    db.User
	Slices  map[string]int64
	Project []string
}

// QueueDigests plans one letter per person and week, on Monday morning in their time zone.
func (s *Service) QueueDigests(ctx context.Context) error {
	users, err := s.q.DigestUsers(ctx)
	if err != nil {
		return translate(err)
	}
	for _, u := range users {
		at := s.now().In(domain.Location(u.Tz))
		if at.Weekday() != time.Monday || at.Hour() < 9 {
			continue
		}
		week := at.Format(time.DateOnly)
		tag, err := s.pool.Exec(ctx, `insert into jobs (kind, key, payload, max_attempts) select $1, $2, $3, 3 where not exists (select 1 from jobs where kind = $1 and key = $2)`, JobDigest, u.ID.String()+"/"+week, raw(map[string]any{"user": u.ID}))
		if err != nil {
			return translate(err)
		}
		_ = tag
	}
	return nil
}

func (s *Service) Digest(ctx context.Context, user uuid.UUID) (Digest, error) {
	u, err := s.q.GetUser(ctx, user)
	if err != nil {
		return Digest{}, translate(err)
	}
	d := Digest{User: u, Slices: map[string]int64{}}
	a := As(u, domain.SourceSystem)
	for _, slice := range Slices {
		f := Filter{Slice: slice}
		if slice != "reply" {
			mine, err := s.Projects(ctx, a, "mine", "")
			if err != nil {
				return d, err
			}
			for _, p := range mine {
				f.Projects = append(f.Projects, p.Key)
			}
			if len(mine) == 0 {
				continue
			}
		}
		if d.Slices[slice], err = s.count(ctx, a, f, nil); err != nil {
			return d, err
		}
	}
	return d, nil
}

func itoa(n int64) string { return strings.TrimSpace(string(raw(n))) }
