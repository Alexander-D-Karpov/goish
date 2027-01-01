// Package push sends browser notifications through the standard Web Push protocol.
package push

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/i18n"
	"go.akarpov.ru/goish/internal/metrics"
	"go.akarpov.ru/goish/internal/service"
)

type Sender struct {
	svc                      *service.Service
	public, private, contact string
	http                     *http.Client
}

func New(svc *service.Service, public, private, contact string) *Sender {
	d := &net.Dialer{Timeout: 5 * time.Second, Control: outside}
	return &Sender{svc, public, private, contact, &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DialContext: d.DialContext, Proxy: http.ProxyFromEnvironment}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// outside stops a made-up endpoint from reaching the internal network.
func outside(_, address string, _ syscall.RawConn) error {
	a, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := a.Addr().Unmap(); !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return errors.New("push endpoint is not public")
	}
	return nil
}

func Keys() (public, private string, err error) {
	private, public, err = webpush.GenerateVAPIDKeys()
	return public, private, err
}

type message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	Tag   string `json:"tag"`
	ID    int64  `json:"id"`
}

// Send shows only text the owner of the subscription may read right now.
func (s *Sender) Send(ctx context.Context, notification int64) error {
	l, err := s.svc.Letter(ctx, notification)
	if err != nil {
		return err
	}
	if l.Read {
		return nil
	}
	title, body := Text(l)
	payload, err := json.Marshal(message{title, body, l.URL, l.Issue, l.ID})
	if err != nil {
		return err
	}
	list, err := s.svc.PushTargets(ctx, l.User.ID)
	if err != nil {
		return err
	}
	var problem error
	for _, p := range list {
		res, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{Endpoint: p.Endpoint, Keys: webpush.Keys{P256dh: p.P256dh, Auth: p.Auth}},
			&webpush.Options{HTTPClient: s.http, Subscriber: s.contact, VAPIDPublicKey: s.public, VAPIDPrivateKey: s.private, TTL: 24 * 3600, Urgency: webpush.UrgencyNormal})
		if err != nil {
			metrics.Push.WithLabelValues("error").Inc()
			problem = errors.New("push service is not reachable")
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		res.Body.Close()
		switch {
		case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
			metrics.Push.WithLabelValues("expired").Inc()
			if err := s.svc.DropPush(ctx, p.Endpoint); err != nil {
				return err
			}
		case res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests:
			metrics.Push.WithLabelValues("retry").Inc()
			problem = errors.New("push service is busy")
		case res.StatusCode >= 300:
			metrics.Push.WithLabelValues("rejected").Inc()
		default:
			metrics.Push.WithLabelValues("sent").Inc()
		}
	}
	return problem
}

var headlines = map[string]string{
	"assigned": "%s: the assignee changed", "mention": "%s: you were mentioned", "comment": "%s: new comment", "status": "%s: the status changed", "question": "%s: the team asks a question",
	"reply": "%s: the author answered", "report": "%s: new report", "decision": "%s: a decision on the report", "due": "%s: the due date is here", "unblocked": "%s: a blocker changed", "agent": "%s: your agent took the issue",
}

// Text is shared by push messages and mail subjects.
func Text(l service.Letter) (string, string) {
	lang := i18n.Pick(l.User.Lang, "")
	switch l.Kind {
	case "reminder":
		return i18n.T(lang, "Time to return to an idea"), l.Title
	case "invited":
		return i18n.T(lang, "You are invited to %s", l.Get("name")), i18n.T(lang, "Open the tracker to accept")
	case "transfer":
		return i18n.T(lang, "You are offered to own %s", l.Get("name")), i18n.T(lang, "Open the tracker to accept")
	}
	if l.Get("to_group") == domain.GroupTesting {
		return i18n.T(lang, "%s is ready for testing", l.Issue), l.Title
	}
	if l.Agent() && l.Get("change") == "created" {
		return i18n.T(lang, "Agent created %s", l.Issue), l.Title
	}
	head := i18n.T(lang, headlines[l.Kind], l.Issue)
	if to := l.Get("to"); l.Kind == "status" && to != "" {
		head = l.Issue + ": " + i18n.T(lang, to)
	}
	return head, l.Title
}
