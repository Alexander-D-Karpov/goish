// Package mailer sends letters over SMTP submission and reads answers over IMAP.
package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-message/mail"
	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/config"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/i18n"
	"go.akarpov.ru/goish/internal/metrics"
	"go.akarpov.ru/goish/internal/push"
	"go.akarpov.ru/goish/internal/service"
)

type Mailer struct {
	svc      *service.Service
	cfg      config.Mail
	log      *slog.Logger
	tls      *tls.Config
	implicit bool
}

func New(svc *service.Service, cfg config.Mail, log *slog.Logger) *Mailer {
	return &Mailer{svc: svc, cfg: cfg, log: log, implicit: cfg.SMTPPort == 465}
}

// Trust adds a certificate pool, tests use it for their own server.
func (m *Mailer) Trust(c *tls.Config) { m.tls = c }

func (m *Mailer) secure(host string) *tls.Config {
	c := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if m.tls != nil {
		c.RootCAs = m.tls.RootCAs
	}
	return c
}

type letter struct {
	to, subject, text string
	replyTo, id       string
	thread            string
	unsubscribe       string
}

func (m *Mailer) messageID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:]) + "@" + m.cfg.Domain
}

func (m *Mailer) compose(l letter) ([]byte, error) {
	var h mail.Header
	h.SetDate(time.Now())
	h.SetAddressList("From", []*mail.Address{{Name: "goish", Address: m.cfg.From}})
	h.SetAddressList("To", []*mail.Address{{Address: l.to}})
	h.SetSubject(l.subject)
	h.SetMessageID(l.id)
	h.Set("Auto-Submitted", "auto-generated")
	h.Set("X-Auto-Response-Suppress", "All")
	if l.thread != "" {
		h.SetMsgIDList("References", []string{l.thread})
		h.SetMsgIDList("In-Reply-To", []string{l.thread})
	}
	if l.replyTo != "" {
		h.SetAddressList("Reply-To", []*mail.Address{{Address: l.replyTo}})
	}
	if l.unsubscribe != "" {
		h.Set("List-Unsubscribe", "<"+l.unsubscribe+">")
	}
	h.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	var b bytes.Buffer
	w, err := mail.CreateSingleInlineWriter(&b, h)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write([]byte(l.text)); err != nil {
		return nil, err
	}
	return b.Bytes(), w.Close()
}

var errUnknown = errors.New("the connection broke after the letter was sent")

// deliver separates a clear failure from an unknown result, so nobody gets a letter twice.
func (m *Mailer) deliver(ctx context.Context, to string, data []byte) error {
	addr := net.JoinHostPort(m.cfg.SMTPHost, strconv.Itoa(m.cfg.SMTPPort))
	d := &net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	if m.implicit {
		conn = tls.Client(conn, m.secure(m.cfg.SMTPHost))
	}
	c, err := smtp.NewClient(conn, m.cfg.SMTPHost)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if _, on := c.TLSConnectionState(); !on {
		if err := c.StartTLS(m.secure(m.cfg.SMTPHost)); err != nil {
			return err
		}
	}
	if m.cfg.User != "" {
		if err := c.Auth(smtp.PlainAuth("", m.cfg.User, m.cfg.Password, m.cfg.SMTPHost)); err != nil {
			return errors.New("the mail server rejected the account")
		}
	}
	if err := c.Mail(m.cfg.From); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		var answer *textproto.Error
		if errors.As(err, &answer) {
			return err
		}
		return errUnknown
	}
	_ = c.Quit()
	return nil
}

func permanent(err error) bool {
	var answer *textproto.Error
	return errors.As(err, &answer) && answer.Code >= 500
}

// Send mails one notification; closed projects get a neutral text without any content.
func (m *Mailer) Send(ctx context.Context, notification int64) error {
	l, err := m.svc.Letter(ctx, notification)
	if err != nil {
		return err
	}
	if l.User.Email == nil || !l.User.EmailVerified || l.Project == nil || !m.svc.MailAllowed(ctx, l.Project.ID) {
		return nil
	}
	lang := i18n.Pick(l.User.Lang, "")
	out := letter{to: *l.User.Email, id: m.messageID(), thread: "issue-" + l.IssueID.String() + "@" + m.cfg.Domain}
	claimed, err := m.svc.ClaimLetter(ctx, l, out.id)
	if err != nil || !claimed {
		return err
	}
	token, err := m.svc.ReplyToken(ctx, l, out.id)
	if err != nil {
		return err
	}
	if m.cfg.Subaddress {
		name, host, _ := strings.Cut(m.cfg.From, "@")
		out.replyTo = name + "+" + token + "@" + host
	}
	out.unsubscribe = m.svc.BaseURL() + "/mail/off/" + token
	head, title := push.Text(l)
	out.subject = "[" + l.Issue + "] " + strings.TrimSpace(strings.TrimPrefix(head, l.Issue+":"))
	if l.Private {
		out.text = i18n.T(lang, "There is news in %s. Sign in to read it:", l.Issue) + "\n" + l.URL
	} else {
		out.text = title + "\n" + head
		if l.Actor != "" {
			out.text += " · " + l.Actor
		}
		out.text += "\n\n" + l.URL
	}
	out.text += "\n\n-- \n" + i18n.T(lang, "Stop letters about this issue:") + " " + out.unsubscribe + "\n"
	return m.finish(ctx, l, out)
}

func (m *Mailer) finish(ctx context.Context, l service.Letter, out letter) error {
	data, err := m.compose(out)
	if err != nil {
		return err
	}
	err = m.deliver(ctx, out.to, data)
	state, problem := "sent", ""
	switch {
	case errors.Is(err, errUnknown):
		state, problem, err = "unknown", err.Error(), nil
	case err != nil:
		state, problem = "failed", err.Error()
		if permanent(err) {
			err = nil
		}
	}
	metrics.Mail.WithLabelValues("out", state).Inc()
	return errors.Join(err, m.svc.LetterDone(ctx, l, state, problem))
}

// Confirm sends the one-time link that proves an address.
func (m *Mailer) Confirm(ctx context.Context, lang, address, secret string) error {
	data, err := m.compose(letter{to: address, id: m.messageID(), subject: i18n.T(lang, "Confirm your address"),
		text: i18n.T(lang, "Open this link while you are signed in to receive letters from the tracker:") + "\n" + m.svc.BaseURL() + "/mail/confirm#" + secret + "\n"})
	if err != nil {
		return err
	}
	if err := m.deliver(ctx, address, data); err != nil {
		m.log.WarnContext(ctx, "confirmation letter failed", "error", err)
		return domain.ErrUnavailable.WithMessage("The letter could not be sent, try again later")
	}
	return nil
}

var digestLines = []struct{ slice, text string }{
	{"today", "Due today and overdue: %d"}, {"unassigned", "Without an assignee: %d"}, {"review", "In review: %d"}, {"stale", "Quiet for 7 days: %d"}, {"reply", "Waiting for your answer: %d"},
}

func (m *Mailer) Digest(ctx context.Context, user uuid.UUID) error {
	d, err := m.svc.Digest(ctx, user)
	if err != nil || d.User.Email == nil || !d.User.Digest {
		return err
	}
	lang := i18n.Pick(d.User.Lang, "")
	var b strings.Builder
	for _, l := range digestLines {
		if n := d.Slices[l.slice]; n > 0 {
			fmt.Fprintf(&b, "%s\n%s/issues?slice=%s\n\n", i18n.T(lang, l.text, n), m.svc.BaseURL(), l.slice)
		}
	}
	if b.Len() == 0 {
		return nil
	}
	b.WriteString("-- \n" + i18n.T(lang, "Turn off the weekly summary:") + " " + m.svc.BaseURL() + "/settings\n")
	data, err := m.compose(letter{to: *d.User.Email, id: m.messageID(), subject: i18n.T(lang, "Your week in the tracker"), text: b.String()})
	if err != nil {
		return err
	}
	return m.deliver(ctx, *d.User.Email, data)
}
