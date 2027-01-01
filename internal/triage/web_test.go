package triage

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestPublicPagePolicy(t *testing.T) {
	b := &box{t: &Triager{WebHosts: []string{"docs.example.org"}}}
	b.allowLinks("See https://docs.example.org/docs/start. Also https://docs.example.org/lc/hidden")
	for _, v := range []string{"docs.example.org", "https://docs.example.org/", "https://docs.example.org/docs/start", "https://docs.example.org/.well-known/openid-configuration"} {
		if _, err := b.pageURL(v); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
	for _, v := range []string{"https://example.org", "https://docs.example.org.other.test", "http://docs.example.org", "https://alice@docs.example.org", "https://docs.example.org:444", "https://docs.example.org/?q=private", "https://docs.example.org/#private", "https://docs.example.org/lc/hidden", "https://docs.example.org/%2e%2e", "https://docs.example.org/unknown", "https://127.0.0.1"} {
		if _, err := b.pageURL(v); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
	for _, ip := range []string{"127.0.0.1:443", "10.1.1.1:443", "169.254.169.254:443", "192.168.2.1:443", "100.64.1.1:443", "[::1]:443", "[::ffff:127.0.0.1]:443", "8.8.8.8:80"} {
		if publicSocket("tcp", ip, nil) == nil {
			t.Errorf("accepted %q", ip)
		}
	}
	if publicSocket("tcp", "8.8.8.8:443", nil) != nil {
		t.Fatal("public IPv4 was blocked")
	}
}
func TestReadPublicPage(t *testing.T) {
	p, err := parsePage(webPage{Type: "text/html"}, []byte(`<html><title>Login</title><meta property="og:title" content="Example"><script>hidden</script><style>hidden</style><body>Sign in<form><input value="hidden"></form></body></html>`))
	if err != nil || !strings.Contains(p.Text, "Sign in") || !strings.Contains(p.Text, "Example") || strings.Contains(p.Text, "hidden") {
		t.Fatalf("%+v %v", p, err)
	}
	p, err = parsePage(webPage{Type: "application/json"}, []byte(`{"issuer":"https://id.example.org","unrelated":"hidden"}`))
	if err != nil || !strings.Contains(p.Text, "issuer") || strings.Contains(p.Text, "hidden") {
		t.Fatalf("%+v %v", p, err)
	}
}
func TestReadLiveMetadata(t *testing.T) {
	host := os.Getenv("GOISH_TEST_WEB_HOST")
	if host == "" {
		t.Skip("needs a live OIDC provider")
	}
	b := &box{t: &Triager{WebHosts: []string{host}}}
	u, err := b.pageURL(host + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	page, err := readPage(context.Background(), u)
	if err != nil || page.Status != 200 || !strings.Contains(page.Text, "issuer") {
		t.Fatalf("%d %v", page.Status, err)
	}
}
