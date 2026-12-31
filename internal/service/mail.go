package service

import (
	"context"
	"crypto/sha256"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type MailRoute struct {
	Address       string `json:"address"`
	AcceptReports bool   `json:"accept_reports"`
	AcceptReplies bool   `json:"accept_replies"`
	Send          bool   `json:"send"`
}

func (s *Service) MailRoute(ctx context.Context, a *Actor, key string) (MailRoute, error) {
	x, err := s.Allowed(ctx, a, key, Administer)
	if err != nil {
		return MailRoute{}, err
	}
	r, err := s.q.GetRoute(ctx, x.Project.ID)
	if missing(err) {
		return MailRoute{}, nil
	}
	return MailRoute{r.Address, r.AcceptReports, r.AcceptReplies, r.Send}, translate(err)
}

func (s *Service) SetMailRoute(ctx context.Context, a *Actor, key string, in MailRoute) (MailRoute, error) {
	return run(ctx, s, a, "mail_route", in, func(tx *Tx) (MailRoute, error) {
		x, err := s.lockedProject(ctx, tx, key, Administer, -1)
		if err != nil {
			return in, err
		}
		addr, err := mail.ParseAddress(strings.TrimSpace(in.Address))
		if err != nil || addr.Name != "" {
			return in, domain.Invalid("address", "Enter an email address")
		}
		if s.opt.MailDomain != "" && !strings.HasSuffix(strings.ToLower(addr.Address), "@"+strings.ToLower(s.opt.MailDomain)) {
			return in, domain.Invalid("address", "Use an address at %s", s.opt.MailDomain)
		}
		in.Address = strings.ToLower(addr.Address)
		if _, err := tx.SaveRoute(ctx, x.Project.ID, in.Address, in.AcceptReports, in.AcceptReplies, in.Send); err != nil {
			return in, err
		}
		return in, tx.audit(ctx, "mail.route", key, &x.Project.ID, map[string]any{"address": in.Address})
	})
}

// StartEmail returns a one-time secret for the confirmation letter.
func (s *Service) StartEmail(ctx context.Context, a *Actor, address string) (string, string, error) {
	if err := a.interactive(true); err != nil {
		return "", "", err
	}
	addr, err := mail.ParseAddress(strings.TrimSpace(address))
	if err != nil {
		return "", "", domain.Invalid("email", "Enter an email address")
	}
	secret, hash := Secret("")
	return addr.Address, secret, translate(s.q.AddMailConfirmation(ctx, hash, a.User.ID, addr.Address))
}

func (s *Service) ConfirmEmail(ctx context.Context, a *Actor, secret string) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		c, err := tx.TakeMailConfirmation(ctx, Hash(secret))
		if err != nil {
			return err
		}
		if c.UserID != a.User.ID {
			return domain.ErrNotFound
		}
		if _, err := tx.Exec(ctx, `update users set email = null, email_verified = false where lower(email) = lower($1) and id <> $2 and not email_verified`, c.Email, a.User.ID); err != nil {
			return err
		}
		if err := tx.SetEmail(ctx, a.User.ID, &c.Email, true); err != nil {
			return err
		}
		return tx.audit(ctx, "email.confirm", "", nil, nil)
	})
}

// MailAllowed reports whether the project lets the tracker send letters.
func (s *Service) MailAllowed(ctx context.Context, project uuid.UUID) bool {
	r, err := s.q.GetRoute(ctx, project)
	return err == nil && r.Send
}

// ClaimLetter reserves one delivery per event and person.
func (s *Service) ClaimLetter(ctx context.Context, l Letter, messageID string) (bool, error) {
	n, err := s.q.ClaimDelivery(ctx, l.EventID, l.User.ID, messageID)
	return n > 0, translate(err)
}

func (s *Service) LetterDone(ctx context.Context, l Letter, state, problem string) error {
	return translate(s.q.FinishDelivery(ctx, l.EventID, l.User.ID, state, domain.Shorten(problem, 300)))
}

// ReplyToken lets exactly one person answer one issue by mail.
func (s *Service) ReplyToken(ctx context.Context, l Letter, messageID string) (string, error) {
	secret, _ := Secret("")
	secret = strings.ToLower(secret)
	return secret, translate(s.q.AddMailThread(ctx, Hash(secret), l.User.ID, *l.IssueID, messageID))
}

// Unfollow handles the link at the bottom of a letter.
func (s *Service) Unfollow(ctx context.Context, token string) (string, error) {
	t, err := s.q.ThreadByToken(ctx, Hash(token))
	if err != nil {
		return "", translate(err)
	}
	i, err := s.q.GetIssue(ctx, t.IssueID)
	if err != nil {
		return "", translate(err)
	}
	p, err := s.q.GetProject(ctx, i.ProjectID)
	if err != nil {
		return "", translate(err)
	}
	return refOf(p.Key, i.Number), translate(s.q.SetSubscription(ctx, t.UserID, t.IssueID, true))
}

// Inbound is a parsed letter; Trusted means the gateway proved the sender.
type Inbound struct {
	Mailbox    string
	Validity   uint32
	UID        uint32
	From       string
	To         []string
	MessageID  string
	References []string
	Subject    string
	Text       string
	Trusted    bool
	Automatic  bool
}

// Receive stores the letter and the read position together, so nothing is lost or repeated.
func (s *Service) Receive(ctx context.Context, m Inbound) (string, error) {
	state := ""
	err := s.tx(ctx, &Actor{Source: domain.SourceMail, Client: "Mail"}, func(tx *Tx) error {
		if err := tx.SaveCursor(ctx, m.Mailbox, int64(m.Validity), int64(m.UID)); err != nil {
			return err
		}
		var err error
		state, err = tx.receive(ctx, m)
		return err
	})
	return state, err
}

func (tx *Tx) receive(ctx context.Context, m Inbound) (string, error) {
	in := db.AddInboundParams{Dedup: m.dedup(), Sender: domain.Shorten(m.From, 300), Text: domain.Shorten(m.Text, 2000), State: "ignored"}
	issue, owner, project, reason := tx.mailRoute(ctx, m)
	in.Reason = reason
	var user *db.User
	if owner != nil {
		if u, err := tx.GetUser(ctx, *owner); err == nil {
			user = &u
		}
	} else if u, err := one[db.User](ctx, tx.Tx, `select * from users where lower(email) = lower($1) and email_verified and blocked_at is null limit 1`, m.From); err == nil {
		user = &u
	}
	if project != nil {
		in.ProjectID = &project.ID
	}
	if issue != nil {
		in.IssueID = &issue.ID
	}
	switch {
	case m.Automatic:
		in.Reason = "automatic"
	case reason != "" || user == nil:
		in.Reason = cmpText(reason, "unknown sender")
	case strings.TrimSpace(m.Text) == "":
		in.Reason = "empty"
	case owner != nil && !strings.EqualFold(deref(user.Email), m.From):
		in.State, in.UserID, in.Reason = "held", nil, "another sender"
	default:
		in.UserID, in.State = &user.ID, "posted"
		if !m.Trusted {
			in.State, in.Reason, in.ExpiresAt = "draft", "sender not proven", ptr(tx.s.now().Add(7*24*time.Hour))
		}
	}
	row, err := tx.AddInbound(ctx, in)
	if missing(err) {
		return "repeated", nil
	}
	if err != nil || row.State != "posted" {
		return row.State, err
	}
	post := func() error { return tx.postInbound(ctx, user, row, m) }
	if err := tx.savepoint(ctx, post); err != nil {
		e := domain.AsError(err)
		if e.Status >= 500 {
			return "", err
		}
		_, err := tx.Exec(ctx, `update inbound_messages set state = 'held', reason = $2 where id = $1`, row.ID, e.Error())
		return "held", err
	}
	return "posted", nil
}

func cmpText(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (m Inbound) dedup() []byte {
	h := sha256.New()
	id := m.MessageID
	if id == "" {
		id = m.Subject + "\x00" + m.Text
	}
	h.Write([]byte(strings.ToLower(strings.Join(m.To, ",")) + "\x00" + strings.ToLower(m.From) + "\x00" + id))
	return h.Sum(nil)
}

// mailRoute prefers the personal reply address, then the thread, then the project address.
func (tx *Tx) mailRoute(ctx context.Context, m Inbound) (*db.Issue, *uuid.UUID, *db.Project, string) {
	var thread *db.MailThread
	for _, to := range m.To {
		local, _, _ := strings.Cut(to, "@")
		if _, token, ok := strings.Cut(local, "+"); ok {
			if t, err := tx.ThreadByToken(ctx, Hash(strings.ToLower(token))); err == nil {
				thread = &t
			}
		}
	}
	if thread == nil && len(m.References) > 0 {
		if t, err := tx.ThreadByMessage(ctx, m.References); err == nil {
			thread = &t
		}
	}
	var route *db.MailRoute
	for _, to := range m.To {
		if r, err := tx.RouteByAddress(ctx, to); err == nil {
			route = &r
		}
	}
	if thread != nil {
		i, err := tx.GetIssue(ctx, thread.IssueID)
		if err != nil {
			return nil, nil, nil, "no address"
		}
		p, err := tx.GetProject(ctx, i.ProjectID)
		if err != nil || (route != nil && route.ProjectID != p.ID) {
			return nil, nil, nil, "address and thread differ"
		}
		if r, err := tx.GetRoute(ctx, p.ID); err != nil || !r.AcceptReplies {
			return nil, nil, nil, "replies are off"
		}
		return &i, &thread.UserID, &p, ""
	}
	if route == nil {
		return nil, nil, nil, "no address"
	}
	if !route.AcceptReports {
		return nil, nil, nil, "reports are off"
	}
	p, err := tx.GetProject(ctx, route.ProjectID)
	if err != nil {
		return nil, nil, nil, "no address"
	}
	return nil, nil, &p, ""
}

func (tx *Tx) postInbound(ctx context.Context, u *db.User, row db.InboundMessage, m Inbound) error {
	was := tx.actor
	defer func() { tx.actor = was }()
	tx.actor = &Actor{User: u, Source: domain.SourceMail, Client: "Mail"}
	if row.IssueID != nil {
		i, x, err := tx.lock(ctx, row.IssueID.String(), Comment, -1)
		if err != nil {
			return err
		}
		_, err = tx.comment(ctx, x, i, AddComment{Body: m.Text}, "comment")
		return err
	}
	x, err := tx.require(ctx, *row.ProjectID, Report)
	if err != nil {
		return err
	}
	in := SubmitReport{Text: m.Text}
	if subject := strings.TrimSpace(m.Subject); subject != "" && !strings.HasPrefix(m.Text, subject) {
		in.Text = strings.TrimSpace(subject + "\n\n" + m.Text)
	}
	if r := []rune(in.Text); len(r) > 2000 {
		in.Text = string(r[:2000])
	}
	if err := in.validate(); err != nil {
		return err
	}
	reason, err := tx.suspicion(ctx, x, in)
	if err != nil {
		return err
	}
	if reason != "" {
		_, err := tx.Hold(ctx, db.HoldParams{ProjectID: x.Project.ID, UserID: u.ID, Text: in.Text, Payload: raw(in), Channel: domain.SourceMail, Reason: reason})
		return err
	}
	i, err := tx.report(ctx, x, in)
	if err != nil {
		return err
	}
	return tx.SetInbound(ctx, row.ID, "posted", &i.ID)
}

func (s *Service) MailCursor(ctx context.Context, mailbox string) (uint32, uint32, error) {
	c, err := s.q.GetCursor(ctx, mailbox)
	if missing(err) {
		return 0, 0, nil
	}
	return uint32(c.UidValidity), uint32(c.Uid), translate(err)
}

func (s *Service) Drafts(ctx context.Context, a *Actor) ([]db.OwnDraftsRow, error) {
	if err := a.interactive(false); err != nil {
		return nil, err
	}
	d, err := s.q.OwnDrafts(ctx, &a.User.ID)
	return d, translate(err)
}

// DecideDraft lets the account owner publish a letter whose sender was not proven.
func (s *Service) DecideDraft(ctx context.Context, a *Actor, id uuid.UUID, publish bool) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	return s.tx(ctx, a, func(tx *Tx) error {
		m, err := tx.LockInbound(ctx, id, &a.User.ID)
		if err != nil {
			return err
		}
		if !publish {
			return tx.SetInbound(ctx, id, "ignored", nil)
		}
		if err := tx.postInbound(ctx, a.User, m, Inbound{Text: m.Text}); err != nil {
			return err
		}
		return tx.SetInbound(ctx, id, "posted", m.IssueID)
	})
}

// MailKinds are the notification types that may leave by mail.
var MailKinds = slices.DeleteFunc(slices.Clone(NoticeKinds), func(k string) bool { return k == "agent" || k == "reminder" })
