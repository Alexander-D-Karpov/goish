package push

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testkit.Clean()
	os.Exit(code)
}

// open decrypts a message the way a browser does (RFC 8188 and RFC 8291).
func open(t *testing.T, key *ecdh.PrivateKey, auth, body []byte) []byte {
	t.Helper()
	salt, size := body[:16], int(body[20])
	sender, data := body[21:21+size], body[21+size:]
	pub, err := ecdh.P256().NewPublicKey(sender)
	check(t, err)
	shared, err := key.ECDH(pub)
	check(t, err)
	ikm, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(key.PublicKey().Bytes())+string(sender), 32)
	check(t, err)
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	check(t, err)
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	check(t, err)
	block, err := aes.NewCipher(cek)
	check(t, err)
	gcm, err := cipher.NewGCM(block)
	check(t, err)
	plain, err := gcm.Open(nil, nonce, data, nil)
	check(t, err)
	return []byte(strings.TrimRight(string(plain), "\x00\x02"))
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestBrowserReadsTheMessage(t *testing.T) {
	svc := testkit.Service(t)
	owner, author := testkit.User(t, svc, "owner"), testkit.User(t, svc, "author")
	testkit.Project(t, svc, owner, "AEGO", true)
	var bodies [][]byte
	status := http.StatusCreated
	browser := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") || r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") == "" {
			t.Errorf("wrong headers: %v", r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, b)
		w.WriteHeader(status)
	}))
	t.Cleanup(browser.Close)
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	check(t, err)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	var in service.PushInput
	in.Endpoint = browser.URL + "/send/1"
	in.Keys.P256dh, in.Keys.Auth = base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(auth)
	check(t, svc.AddPush(t.Context(), owner, in, "Test"))
	report, err := svc.SubmitReport(t.Context(), author, "AEGO", service.SubmitReport{Text: "The window is empty after a resize"})
	check(t, err)
	for range 3 {
		_, err = svc.Deliver(t.Context())
		check(t, err)
	}
	var id int64
	check(t, svc.Pool().QueryRow(t.Context(), `select id from notifications where user_id = $1 order by id desc limit 1`, owner.User.ID).Scan(&id))
	public, private, err := Keys()
	check(t, err)
	s := New(svc, public, private, "mailto:me@example.test")
	s.http = browser.Client()
	check(t, s.Send(t.Context(), id))
	if len(bodies) != 1 {
		t.Fatal("one message is expected", len(bodies))
	}
	var m message
	check(t, json.Unmarshal(open(t, key, auth, bodies[0]), &m))
	if !strings.Contains(m.Title, report.Key) || m.URL == "" {
		t.Fatalf("%+v", m)
	}
	status = http.StatusGone
	check(t, s.Send(t.Context(), id))
	if left, _ := svc.PushTargets(t.Context(), owner.User.ID); len(left) != 0 {
		t.Fatal("a closed subscription must go away")
	}
}

func TestInsideAddressesAreClosed(t *testing.T) {
	for address, closed := range map[string]bool{"127.0.0.1:443": true, "10.0.0.5:443": true, "[::1]:443": true, "169.254.169.254:80": true, "[::ffff:192.168.1.1]:443": true, "8.8.8.8:443": false} {
		if got := outside("tcp", address, nil) != nil; got != closed {
			t.Errorf("%s: %v", address, got)
		}
	}
}
