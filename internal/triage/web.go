package triage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/html"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

const pageLimit = 512 << 10

var pagePath = regexp.MustCompile(`^/[A-Za-z0-9._/-]{0,220}$`)
var blockedPath = regexp.MustCompile(`(?i)/(lc|reset|logout|signup|signout|confirm|verify|token|invite|authorize|callback|admin|settings|api|auth|oauth|oauth2)(/|$)`)

type pageTarget struct{ origin, path string }

func (p pageTarget) String() string { return p.origin + p.path }

func (b *box) pageURL(raw string) (pageTarget, error) {
	bad := errors.New("use a public HTTPS page on a configured host without credentials, parameters or fragments")
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.Host != u.Hostname() || strings.ContainsAny(raw, "%?#") || domain.HasSecret(raw) {
		return pageTarget{}, bad
	}
	u.Host = strings.ToLower(u.Host)
	idx := slices.Index(b.t.WebHosts, u.Host)
	if idx < 0 {
		return pageTarget{}, bad
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if !pagePath.MatchString(u.Path) || strings.Contains(u.Path, "//") || path.Clean(u.Path) != strings.TrimSuffix(u.Path, "/") && u.Path != "/" || blockedPath.MatchString(u.Path) {
		return pageTarget{}, bad
	}
	switch u.Path {
	case "/", "/.well-known/openid-configuration", "/.well-known/oauth-authorization-server":
	default:
		// A model cannot invent paths containing private data. Only follow an exact
		// public link supplied by the user or returned by the search service.
		if !slices.Contains(b.links, u.String()) {
			return pageTarget{}, bad
		}
	}
	return pageTarget{origin: "https://" + b.t.WebHosts[idx], path: u.Path}, nil
}

var publicLinks = regexp.MustCompile(`https://[a-zA-Z0-9.-]+/[a-zA-Z0-9._/-]+(?:[?#][^\s]*)?`)

func (b *box) allowLinks(text string) {
	for _, link := range publicLinks.FindAllString(text, 24) {
		b.links = append(b.links, strings.TrimSuffix(link, "."))
	}
}

// Check the address actually used by the socket after DNS resolution. Use IPv4
// directly, with no proxy, alternate scheme, automatic redirects or cookie jar.
func publicSocket(_, address string, _ syscall.RawConn) error {
	a, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := a.Addr().Unmap()
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || a.Port() != 443 {
		return errors.New("not a public HTTPS destination")
	}
	for _, p := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4"} {
		if netip.MustParsePrefix(p).Contains(ip) {
			return errors.New("reserved network")
		}
	}
	return nil
}

type webPage struct {
	URL    string `json:"url"`
	Status int    `json:"status"`
	Type   string `json:"content_type"`
	Text   string `json:"text"`
}

func readPage(ctx context.Context, address pageTarget) (webPage, error) {
	result := webPage{URL: address.String()}
	dialer := net.Dialer{Control: publicSocket}
	client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", addr)
		},
		MaxResponseHeaderBytes: 32 << 10, DisableKeepAlives: true,
	}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.origin, nil)
	if err != nil {
		return result, err
	}
	req.URL.Path = address.path
	req.Header.Set("User-Agent", "goish/1.1 (+public page reader)")
	req.Header.Set("Accept", "text/html, application/json, text/plain")
	resp, err := client.Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	result.Status = resp.StatusCode
	result.Type, _, _ = mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK {
		return result, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, pageLimit+1))
	if err != nil || len(data) > pageLimit {
		return result, errors.New("page exceeds limit or could not be read")
	}
	return parsePage(result, data)
}

func parsePage(page webPage, data []byte) (webPage, error) {
	var text string
	switch page.Type {
	case "text/html":
		z := html.NewTokenizer(strings.NewReader(string(data)))
		var parts []string
		for {
			tt := z.Next()
			if tt == html.ErrorToken {
				break
			}
			if tt == html.TextToken {
				if s := strings.TrimSpace(string(z.Text())); s != "" {
					parts = append(parts, s)
				}
			}
			if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
				continue
			}
			tok := z.Token()
			switch tok.Data {
			case "script", "style", "noscript", "template", "svg", "textarea", "iframe":
				if tt == html.StartTagToken {
					for {
						kind := z.Next()
						if kind == html.ErrorToken || kind == html.EndTagToken && z.Token().Data == tok.Data {
							break
						}
					}
				}
			case "meta":
				var key, value string
				for _, a := range tok.Attr {
					switch a.Key {
					case "name", "property":
						key = strings.ToLower(a.Val)
					case "content":
						value = a.Val
					}
				}
				if slices.Contains([]string{"description", "generator", "og:title", "og:description", "og:site_name"}, key) {
					parts = append(parts, key+" "+value)
				}
			}
		}
		text = strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	case "application/json", "application/ld+json":
		var obj map[string]any
		if json.Unmarshal(data, &obj) != nil {
			return page, errors.New("invalid metadata")
		}
		keep := map[string]any{}
		for _, key := range []string{"issuer", "authorization_endpoint", "token_endpoint", "userinfo_endpoint", "jwks_uri", "end_session_endpoint", "scopes_supported", "grant_types_supported", "name", "description", "version", "status"} {
			if v, ok := obj[key]; ok {
				keep[key] = v
			}
		}
		raw, _ := json.Marshal(keep)
		text = string(raw)
	case "text/plain":
		text = string(data)
	default:
		return page, errors.New("unsupported content type")
	}
	if domain.HasSecret(text) {
		return page, errors.New("page omitted because it may contain confidential data")
	}
	page.Text = domain.Shorten(text, 5500)
	return page, nil
}

func (b *box) fetchPage(ctx context.Context, run *service.Run, l look) finding {
	f := finding{Look: l}
	address, err := b.pageURL(l.Query)
	if err != nil || b.fetches >= 4 {
		f.Error = "Use a configured public HTTPS site, at most four requests per run."
		return f
	}
	b.fetches++
	step, err := run.Step(ctx, "web_fetch", address.String(), false)
	if err != nil {
		f.Error = "Page unavailable"
		return f
	}
	page, err := readPage(ctx, address)
	if err != nil {
		f.Error = "Could not read public content. Do not claim verification."
	} else {
		f.Result = page
	}
	if err := step.End(ctx, address.String(), page.Status, err == nil); err != nil {
		f.Error = "Page unavailable"
	}
	return f
}
