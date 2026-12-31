package codex

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain doubles as a small imitation of codex app-server.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "app-server" {
		imitate()
		return
	}
	os.Exit(m.Run())
}

func imitate() {
	home := os.Getenv("CODEX_HOME")
	auth := filepath.Join(home, "auth")
	say := func(s string, args ...any) { fmt.Printf(s+"\n", args...) }
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 8<<20)
	for in.Scan() {
		var f frame
		_ = json.Unmarshal(in.Bytes(), &f)
		ok := func(result string) { say(`{"id":%s,"result":%s}`, f.ID, result) }
		switch f.Method {
		case "initialize":
			ok(`{"userAgent":"goish/0.180.0 (test)"}`)
		case "account/read":
			if _, err := os.Stat(auth); err != nil {
				ok(`{"account":null,"requiresOpenaiAuth":true}`)
				continue
			}
			ok(`{"account":{"type":"chatgpt","email":"person@example.test","planType":"plus"},"requiresOpenaiAuth":true}`)
		case "account/rateLimits/read":
			ok(`{"rateLimits":{"primary":{"usedPercent":12,"windowDurationMins":300,"resetsAt":1800000000}}}`)
		case "model/list":
			ok(`{"data":[{"model":"m1","displayName":"Model","isDefault":true,"supportedReasoningEfforts":[{"reasoningEffort":"low"}]}]}`)
		case "account/login/start":
			if strings.Contains(string(f.Params), "apiKey") {
				_ = os.WriteFile(auth, nil, 0o600)
				ok(`{"type":"apiKey"}`)
				continue
			}
			ok(`{"type":"chatgptDeviceCode","loginId":"l1","userCode":"AB-CD","verificationUrl":"` + os.Getenv("PATH") + `"}`)
			go func() {
				time.Sleep(150 * time.Millisecond)
				_ = os.WriteFile(auth, nil, 0o600)
				say(`{"method":"account/login/completed","params":{"loginId":"l1","success":true}}`)
			}()
		case "account/logout":
			_ = os.Remove(auth)
			ok(`{}`)
		case "thread/start":
			ok(`{"model":"m1","thread":{"id":"t1"}}`)
		case "turn/start":
			ok(`{"turn":{"id":"u1"}}`)
			say(`{"id":900,"method":"item/commandExecution/requestApproval","params":{}}`)
			switch text := string(f.Params); {
			case strings.Contains(text, "say-tool"):
				say(`{"method":"item/completed","params":{"threadId":"t1","item":{"type":"commandExecution"}}}`)
			case strings.Contains(text, "say-quota"):
				say(`{"method":"turn/completed","params":{"threadId":"t1","turn":{"status":"failed","error":{"message":"secret","codexErrorInfo":"usageLimitExceeded"}}}}`)
				continue
			case strings.Contains(text, "say-hang"):
				continue
			case strings.Contains(text, "say-crash"):
				os.Exit(3)
			}
			say(`{"method":"item/completed","params":{"threadId":"t1","item":{"type":"agentMessage","text":"{\"title\":\"ok\"}"}}}`)
			say(`{"method":"thread/tokenUsage/updated","params":{"threadId":"t1","tokenUsage":{"total":{"inputTokens":10,"outputTokens":3}}}}`)
			say(`{"method":"turn/completed","params":{"threadId":"t1","turn":{"status":"completed"}}}`)
		default:
			if len(f.ID) > 0 && f.Method != "" {
				ok(`{}`)
			}
		}
	}
}

func analyst(t *testing.T, page string) *Client {
	t.Helper()
	t.Setenv("PATH", page)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewAnalyst(exe, t.TempDir(), 2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(a.Handler("shared"))
	t.Cleanup(func() { a.Close(); s.Close() })
	return NewClient(s.URL, "shared")
}

func TestT60T61Login(t *testing.T) {
	c := analyst(t, "https://auth.openai.com/device")
	if s := c.Status(t.Context()); !s.Online || s.Connected || s.Version != "0.180.0" {
		t.Fatalf("%+v", s)
	}
	l, err := c.StartLogin(t.Context())
	if err != nil || l.Code != "AB-CD" {
		t.Fatal(l, err)
	}
	if _, err := c.StartLogin(t.Context()); AsProblem(err).Code != Busy {
		t.Fatal("a second attempt must wait")
	}
	if err := c.CancelLogin(t.Context(), l.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if s, err := c.LoginState(t.Context(), l.ID); err != nil || s.State != "cancelled" || s.Code != "" {
		t.Fatal(s, err)
	}
	if err := c.Logout(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := c.Key(t.Context(), "sk-secret"); err != nil {
		t.Fatal(err)
	}
	s := c.Status(t.Context())
	b, _ := json.Marshal(s)
	if !s.Connected || strings.Contains(string(b), "person@") || strings.Contains(string(b), "sk-secret") || len(s.Limits) != 1 {
		t.Fatalf("%s", b)
	}
	if NewClient(c.base, "wrong").Status(t.Context()).Online {
		t.Fatal("the secret is not checked")
	}
	if _, err := analyst(t, "https://auth.openai.com.evil.test/").StartLogin(t.Context()); AsProblem(err).Code != Refused {
		t.Fatal("an unknown sign-in page was accepted")
	}
}

func TestRun(t *testing.T) {
	c := analyst(t, "x")
	r, err := c.Run(t.Context(), Request{Prompt: "hi", Schema: json.RawMessage(`{}`)})
	if err != nil || string(r.Output) != `{"title":"ok"}` || r.TokensIn != 10 {
		t.Fatal(r, err)
	}
	for prompt, code := range map[string]string{"say-tool": Refused, "say-quota": Quota, "say-crash": Offline} {
		_, err := c.Run(t.Context(), Request{Prompt: prompt, Schema: json.RawMessage(`{}`)})
		if p := AsProblem(err); p.Code != code || strings.Contains(p.Text, "secret") {
			t.Errorf("%s: %v", prompt, err)
		}
	}
	if _, err := c.Run(t.Context(), Request{Prompt: "again", Schema: json.RawMessage(`{}`)}); err != nil {
		t.Fatal("codex must restart after a crash", err)
	}
}

// TestReal checks the pinned Codex without an account: set GOISH_CODEX_BIN.
func TestReal(t *testing.T) {
	bin := os.Getenv("GOISH_CODEX_BIN")
	if bin == "" {
		t.Skip("GOISH_CODEX_BIN is empty")
	}
	a, err := NewAnalyst(bin, t.TempDir(), 1, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	s := a.Status(t.Context())
	t.Logf("%+v", s)
	if !s.Online || s.Connected || s.Version == "" {
		t.Fatal("unexpected state")
	}
	_, err = a.Run(t.Context(), Request{Prompt: "hi", Instructions: "x", Schema: json.RawMessage(`{"type":"object"}`), Seconds: 20})
	t.Log(err)
	if p := AsProblem(err); p.Code != SignedOut && p.Code != Offline && p.Code != Timeout {
		t.Fatal(p)
	}
}
