package mailer

import (
	"bufio"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"go.akarpov.ru/goish/internal/config"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testkit.Clean()
	os.Exit(code)
}

// certificates borrows a self-signed pair valid for 127.0.0.1.
func certificates(t *testing.T) (server, client *tls.Config) {
	t.Helper()
	s := httptest.NewTLSServer(nil)
	t.Cleanup(s.Close)
	return &tls.Config{Certificates: s.TLS.Certificates}, s.Client().Transport.(*http.Transport).TLSClientConfig
}

func smtpServer(t *testing.T, c *tls.Config) (int, chan string) {
	t.Helper()
	l, err := tls.Listen("tcp", "127.0.0.1:0", c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	got := make(chan string, 10)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				say := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
				say("220 test")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					switch cmd := strings.ToUpper(line); {
					case strings.HasPrefix(cmd, "EHLO"):
						say("250-test\r\n250 AUTH PLAIN")
					case strings.HasPrefix(cmd, "AUTH"):
						say("235 ok")
					case strings.HasPrefix(cmd, "DATA"):
						say("354 go")
						var b strings.Builder
						for {
							l, _ := r.ReadString('\n')
							if l == ".\r\n" {
								break
							}
							b.WriteString(l)
						}
						got <- b.String()
						say("250 ok")
					case strings.HasPrefix(cmd, "QUIT"):
						say("221 bye")
						return
					default:
						say("250 ok")
					}
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, got
}

func TestT73T75Mail(t *testing.T) {
	server, client := certificates(t)
	svc := testkit.Service(t)
	a, b := testkit.User(t, svc, "owner"), testkit.User(t, svc, "author")
	testkit.Project(t, svc, a, "AEGO", false)
	testkit.Member(t, svc, a, "AEGO", "author", "member")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := svc.SetMailRoute(t.Context(), a, "AEGO", service.MailRoute{Address: "aego@mail.test", AcceptReports: true, AcceptReplies: true, Send: true})
	check(err)
	kinds := []string{"comment"}
	_, err = svc.UpdateProfile(t.Context(), b, service.ProfileInput{Mail: &kinds})
	check(err)
	i := testkit.Issue(t, svc, b, "AEGO", service.CreateIssue{Title: "PRIVATE TITLE"})
	_, err = svc.AddComment(t.Context(), a, i.Key, service.AddComment{Body: "PRIVATE BODY"})
	check(err)
	for {
		n, err := svc.Deliver(t.Context())
		check(err)
		if n == 0 {
			break
		}
	}
	rows, _, err := svc.Notifications(t.Context(), b, 0)
	check(err)

	port, sent := smtpServer(t, server)
	mem := imapmemserver.New()
	user := imapmemserver.NewUser("tracker", "pw")
	check(user.Create("INBOX", nil))
	mem.AddUser(user)
	is := imapserver.New(&imapserver.Options{NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
		return mem.NewSession(), nil, nil
	}, Caps: imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}}})
	l, err := tls.Listen("tcp", "127.0.0.1:0", server)
	check(err)
	go func() { _ = is.Serve(l) }()
	t.Cleanup(func() { is.Close() })

	m := New(svc, config.Mail{SMTPHost: "127.0.0.1", SMTPPort: port, IMAPHost: "127.0.0.1", IMAPPort: l.Addr().(*net.TCPAddr).Port, User: "tracker", Password: "pw", From: "tracker@mail.test", Domain: "mail.test", Mailbox: "INBOX", Subaddress: true, TrustedHosts: []string{"mx.mail.test"}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.Trust(client)
	m.implicit = true
	check(m.Send(t.Context(), rows[0].ID))
	text := <-sent
	if strings.Contains(text, "PRIVATE") || !strings.Contains(text, "[AEGO-1]") || !strings.Contains(text, "/i/AEGO-1") {
		t.Fatal(text)
	}
	check(m.Send(t.Context(), rows[0].ID))
	if len(sent) != 0 {
		t.Fatal("one letter per event and person")
	}
	reply := ""
	for _, h := range strings.Split(text, "\r\n") {
		if v, ok := strings.CutPrefix(h, "Reply-To: "); ok {
			reply = strings.Trim(v, "<>")
		}
	}
	put := func(from, to, id, body, results string) {
		t.Helper()
		letter := "From: " + from + "\r\nTo: " + to + "\r\nSubject: Re: hi\r\nMessage-ID: <" + id + "@x>\r\nAuthentication-Results: " + results + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body
		_, err := user.Append("INBOX", literal{strings.NewReader(letter)}, &imap.AppendOptions{})
		check(err)
	}
	pass := "mx.mail.test; dmarc=pass header.from=example.test"
	put("author@example.test", reply, "1", "My answer\r\n\r\nOn Monday x wrote:\r\n> quoted\r\n", pass)
	put("author@example.test", "aego@mail.test", "2", "New report by mail", pass)
	put("author@example.test", "aego@mail.test", "3", "Forged", "evil.test; dmarc=pass header.from=example.test")
	put("owner@example.test", reply, "4", "Stolen thread", pass)
	check(m.Poll(t.Context()))
	check(m.Poll(t.Context()))
	c, err := svc.Comments(t.Context(), a, i.Key, rows[0].CreatedAt, 0)
	check(err)
	if len(c) != 1 || c[0].Body != "My answer" || c[0].Author != "author" {
		t.Fatalf("%+v", c)
	}
	q, err := svc.Triage(t.Context(), a, "", service.Filter{})
	check(err)
	if len(q.Items) != 1 || !strings.Contains(q.Items[0].Title, "New report by mail") {
		t.Fatalf("%+v", q.Items)
	}
	d, err := svc.Drafts(t.Context(), b)
	check(err)
	if len(d) != 1 || d[0].Text != "Forged" {
		t.Fatalf("%+v", d)
	}
}

type literal struct{ *strings.Reader }

func (l literal) Size() int64 { return l.Reader.Size() }

func TestClean(t *testing.T) {
	for in, want := range map[string]string{"hi\n-- \nme": "hi", "ок\n\nпн, 3 янв., Иван пишет:\n> x": "ок", "a\n> b\nc": "a\nc", "x\n---- Original message ----\ny": "x"} {
		if got := clean(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
