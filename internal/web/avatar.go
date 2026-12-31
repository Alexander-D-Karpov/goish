package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"  // registers the decoder
	_ "image/jpeg" // registers the decoder
	"image/png"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	xdraw "golang.org/x/image/draw"

	"github.com/google/uuid"
)

const (
	avatarSize = 96
	avatarLife = 24 * time.Hour
)

// avatarClient cannot reach private networks, whatever address a provider returns.
func avatarClient() *http.Client {
	d := &net.Dialer{Timeout: 4 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if ip := a.Addr().Unmap(); ip.IsPrivate() || !ip.IsGlobalUnicast() {
			return errors.New("the address is not public")
		}
		return nil
	}}
	return &http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{DialContext: d.DialContext, Proxy: http.ProxyFromEnvironment, MaxIdleConns: 4}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || r.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

// serveAvatar hides visitors from outside services: the server loads and redraws the picture itself.
func (s *Web) serveAvatar(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	u, err := s.svc.Queries().GetUser(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	email := ""
	if u.Email != nil && u.EmailVerified {
		email = strings.ToLower(strings.TrimSpace(*u.Email))
	}
	sum := sha256.Sum256([]byte(u.AvatarUrl + "\x00" + email))
	file := filepath.Join(s.store.Root(), "avatars", id.String()+"-"+hex.EncodeToString(sum[:8]))
	if st, err := os.Stat(file); err != nil || time.Since(st.ModTime()) > avatarLife {
		s.loadAvatar(r, file, u.AvatarUrl, email)
	}
	if b, err := os.ReadFile(file); err == nil && len(b) > 0 {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(b)
		return
	}
	hue := int(id[0])*360/256 + 1
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	fmt.Fprintf(w, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 96 96"><rect width="96" height="96" fill="oklch(.55 .07 %d)"/><text x="48" y="50" fill="#fff" font-family="system-ui,sans-serif" font-size="44" font-weight="600" text-anchor="middle" dominant-baseline="central">%s</text></svg>`, hue, svgText(initial(u.Name)))
}

func svgText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// loadAvatar writes an empty file when nobody has a picture, so the question is not repeated every time.
func (s *Web) loadAvatar(r *http.Request, file, provider, email string) {
	var list []string
	if provider != "" {
		list = append(list, provider)
	}
	if email != "" {
		sum := sha256.Sum256([]byte(email))
		list = append(list, "https://gravatar.com/avatar/"+hex.EncodeToString(sum[:])+"?s=192&d=404")
	}
	var out []byte
	for _, u := range list {
		if out = s.fetchAvatar(r, u); out != nil {
			break
		}
	}
	tmp := file + "." + uuid.NewString()[:8]
	if os.WriteFile(tmp, out, 0o640) == nil {
		_ = os.Rename(tmp, file)
	}
}

func (s *Web) fetchAvatar(r *http.Request, u string) []byte {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
	if err != nil || req.URL.Scheme != "https" {
		return nil
	}
	res, err := s.avatar.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 3<<20))
	if err != nil || res.StatusCode != http.StatusOK {
		return nil
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width*cfg.Height > 16_000_000 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, avatarSize, avatarSize))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Over, nil)
	var out bytes.Buffer
	if png.Encode(&out, dst) != nil {
		return nil
	}
	return out.Bytes()
}
