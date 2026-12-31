package mailer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decodes old Russian encodings
	"github.com/emersion/go-message/mail"

	"go.akarpov.ru/goish/internal/metrics"
	"go.akarpov.ru/goish/internal/service"
)

const (
	pollEvery  = time.Minute
	maxLetter  = 5 << 20
	maxLetters = 50
)

// Receive polls the mailbox; the position is stored together with every letter.
func (m *Mailer) Receive(ctx context.Context) {
	if m.cfg.IMAPHost == "" {
		return
	}
	for ctx.Err() == nil {
		if err := m.Poll(ctx); err != nil && ctx.Err() == nil {
			m.log.WarnContext(ctx, "mailbox is not available", "error", err)
		}
		select {
		case <-time.After(pollEvery):
		case <-ctx.Done():
		}
	}
}

func (m *Mailer) Poll(ctx context.Context) error {
	addr := net.JoinHostPort(m.cfg.IMAPHost, strconv.Itoa(m.cfg.IMAPPort))
	c, err := imapclient.DialTLS(addr, &imapclient.Options{TLSConfig: m.secure(m.cfg.IMAPHost), Dialer: &net.Dialer{Timeout: 15 * time.Second}})
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if err := c.Login(m.cfg.User, m.cfg.Password).Wait(); err != nil {
		return errors.New("the mail server rejected the account")
	}
	box, err := c.Select(m.cfg.Mailbox, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return err
	}
	validity, last, err := m.svc.MailCursor(ctx, m.cfg.Mailbox)
	if err != nil {
		return err
	}
	if validity != box.UIDValidity {
		last = 0
	}
	for {
		n, next, err := m.batch(ctx, c, box.UIDValidity, last)
		if err != nil || n == 0 {
			return err
		}
		last = next
	}
}

func (m *Mailer) batch(ctx context.Context, c *imapclient.Client, validity, last uint32) (int, uint32, error) {
	found, err := c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{{imap.UIDRange{Start: imap.UID(last + 1), Stop: 0}}}}, nil).Wait()
	if err != nil {
		return 0, last, err
	}
	n := 0
	for _, uid := range found.AllUIDs() {
		if uint32(uid) <= last {
			continue
		}
		if n++; n > maxLetters {
			break
		}
		section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Offset: 0, Size: maxLetter}}
		rows, err := c.Fetch(imap.UIDSetNum(uid), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}}).Collect()
		if err != nil {
			return n, last, err
		}
		in := service.Inbound{Automatic: true}
		if len(rows) == 1 {
			in = m.parse(rows[0].FindBodySection(section))
		}
		in.Mailbox, in.Validity, in.UID = m.cfg.Mailbox, validity, uint32(uid)
		state, err := m.svc.Receive(ctx, in)
		if err != nil {
			return n, last, err
		}
		metrics.Mail.WithLabelValues("in", state).Inc()
		last = uint32(uid)
	}
	return min(n, maxLetters), last, nil
}

func (m *Mailer) parse(data []byte) service.Inbound {
	var in service.Inbound
	r, err := mail.CreateReader(bytes.NewReader(data))
	if err != nil && !message.IsUnknownCharset(err) {
		in.Automatic = true
		return in
	}
	h := r.Header
	if from, err := h.AddressList("From"); err == nil && len(from) == 1 {
		in.From = strings.ToLower(from[0].Address)
	}
	for _, name := range []string{"To", "Cc", "Delivered-To", "X-Original-To"} {
		if list, err := h.AddressList(name); err == nil {
			for _, a := range list {
				in.To = append(in.To, strings.ToLower(a.Address))
			}
		}
	}
	in.Subject, _ = h.Subject()
	if id, err := h.MessageID(); err == nil {
		in.MessageID = id
	}
	for _, name := range []string{"In-Reply-To", "References"} {
		if ids, err := h.MsgIDList(name); err == nil {
			in.References = append(in.References, ids...)
		}
	}
	in.Automatic = automatic(h) || in.From == "" || strings.EqualFold(in.From, m.cfg.From)
	in.Trusted = m.proven(h, in.From)
	in.Text = clean(text(r))
	return in
}

func automatic(h mail.Header) bool {
	if a := strings.ToLower(h.Get("Auto-Submitted")); a != "" && a != "no" {
		return true
	}
	switch strings.ToLower(h.Get("Precedence")) {
	case "bulk", "junk", "list", "auto_reply":
		return true
	}
	return h.Get("List-Id") != "" || h.Get("X-Autoreply") != "" || strings.Trim(h.Get("Return-Path"), " ") == "<>" || strings.HasPrefix(strings.ToLower(h.Get("Content-Type")), "multipart/report")
}

var headerFrom = regexp.MustCompile(`header\.from=([^\s;]+)`)

// proven believes only a result written on top by our own gateway.
func (m *Mailer) proven(h mail.Header, from string) bool {
	_, host, ok := strings.Cut(from, "@")
	if !ok {
		return false
	}
	server, results, _ := strings.Cut(strings.ToLower(h.Get("Authentication-Results")), ";")
	if f := strings.Fields(server); len(f) > 0 {
		server = f[0]
	}
	known := false
	for _, t := range m.cfg.TrustedHosts {
		known = known || strings.EqualFold(t, server)
	}
	if !known || !strings.Contains(results, "dmarc=pass") {
		return false
	}
	f := headerFrom.FindStringSubmatch(results)
	return f != nil && (f[1] == host || strings.HasSuffix(host, "."+f[1]))
}

func text(r *mail.Reader) string {
	for {
		p, err := r.NextPart()
		if err != nil {
			return ""
		}
		h, ok := p.Header.(*mail.InlineHeader)
		if !ok {
			continue
		}
		if kind, _, _ := h.ContentType(); kind != "text/plain" && kind != "" {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(p.Body, 256<<10))
		if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			return ""
		}
		return string(b)
	}
}

var quoteStart = regexp.MustCompile(`(?i)^\s*(on .+ wrote:|.*(пишет|написал|писал)[^:]*:|-{2,}\s*(original message|исходное сообщение).*|from:\s.+|от:\s.+)\s*$`)

// clean drops quotes and the signature below the answer.
func clean(s string) string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if l == "-- " || l == "--" || quoteStart.MatchString(l) {
			break
		}
		if !strings.HasPrefix(strings.TrimSpace(l), ">") {
			out = append(out, strings.TrimRight(l, " \t"))
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
