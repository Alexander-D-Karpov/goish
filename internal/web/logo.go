package web

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"net/http"
	"strconv"
	"strings"

	xdraw "golang.org/x/image/draw"

	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

// Decode uploads as raster images, strip metadata and preserve the logo's proportions.
func logoPNG(src []byte) ([]byte, error) {
	const size = 160
	cfg, _, err := image.DecodeConfig(bytes.NewReader(src))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 {
		return nil, domain.Invalid("logo", "Choose a PNG or JPEG image up to 4096 pixels per side")
	}
	img, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, domain.ErrInvalid
	}
	side := max(cfg.Width, cfg.Height)
	w, h := max(1, size*cfg.Width/side), max(1, size*cfg.Height/side)
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (p *page) saveLogo() error {
	p.Body = http.MaxBytesReader(p.w, p.Body, 4<<20)
	if err := p.ParseMultipartForm(4 << 20); err != nil {
		return domain.ErrTooLarge
	}
	defer func() { _ = p.MultipartForm.RemoveAll() }()
	if err := p.web.auth.CheckForm(p.Request, p.PostForm.Get("_csrf")); err != nil {
		return err
	}
	version, err := strconv.ParseInt(p.PostForm.Get("version"), 10, 64)
	if err != nil || version < 1 {
		return domain.ErrPrecondition
	}
	key := strings.ToUpper(p.PathValue("key"))
	if _, err = p.web.svc.Allowed(p.ctx(), p.actor, key, service.Configure); err != nil {
		return err
	}
	var data []byte
	if p.PostForm.Get("remove") != "1" {
		f, _, err := p.FormFile("logo")
		if err != nil {
			return domain.ErrInvalid
		}
		defer f.Close()
		var b bytes.Buffer
		if _, err = b.ReadFrom(f); err != nil {
			return err
		}
		data, err = logoPNG(b.Bytes())
		if err != nil {
			return err
		}
	}
	if err = p.web.svc.SaveLogo(p.ctx(), p.actor, key, version, data); err != nil {
		return err
	}
	return p.redirect("/p/" + key + "/settings")
}

func (s *Web) serveLogo(w http.ResponseWriter, r *http.Request) {
	r, err := s.auth.Browser(r)
	if err != nil {
		s.api.Fail(w, r, err)
		return
	}
	a := authn.Actor(r.Context())
	if a == nil {
		a = service.Guest()
	}
	data, public, err := s.svc.Logo(r.Context(), a, strings.ToUpper(r.PathValue("key")))
	if err != nil {
		s.api.Fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	if public {
		w.Header().Set("Cache-Control", "private, max-age=300")
	} else {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	_, _ = w.Write(data)
}
