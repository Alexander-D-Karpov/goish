// Package files keeps uploads on disk under random names and checks their real content.
package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/jpeg"
	_ "image/png" // registers the decoder
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // registers the decoder

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

const (
	MaxFile   = 10 << 20
	maxPixels = 20_000_000
	preview   = 1600
)

type Store struct{ root string }

func Open(root string) (*Store, error) {
	for _, d := range []string{"files", "tmp", "avatars"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o750); err != nil {
			return nil, err
		}
	}
	return &Store{root}, nil
}

func (s *Store) Root() string { return s.root }

// Check proves that the volume accepts writes; readiness depends on it.
func (s *Store) Check() error {
	f, err := os.CreateTemp(filepath.Join(s.root, "tmp"), "check-*")
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

func (s *Store) path(key string) string {
	return filepath.Join(s.root, "files", key[:2], key)
}

func (s *Store) write(key string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Join(s.root, "tmp"), "up-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path(key)), 0o750); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path(key))
}

func (s *Store) Read(key string) (*os.File, error) {
	if !validKey(key) {
		return nil, os.ErrNotExist
	}
	return os.Open(s.path(key))
}

func (s *Store) Delete(key string) error {
	if !validKey(key) {
		return nil
	}
	if err := os.Remove(s.path(key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func validKey(key string) bool {
	return len(key) >= 32 && strings.Trim(key, "0123456789abcdef-p") == ""
}

var kinds = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".txt": "text/plain", ".log": "text/plain"}

// Save checks extension, signature and content before the file gets a permanent name.
func (s *Store) Save(_ context.Context, name string, r io.Reader) (service.StoredFile, error) {
	var f service.StoredFile
	data, err := io.ReadAll(io.LimitReader(r, MaxFile+1))
	if err != nil {
		return f, domain.ErrInvalid.WithMessage("The upload was interrupted")
	}
	if len(data) > MaxFile {
		return f, domain.ErrTooLarge
	}
	mime, ok := kinds[strings.ToLower(filepath.Ext(name))]
	if !ok || len(data) == 0 {
		return f, domain.ErrFileType
	}
	sum := sha256.Sum256(data)
	f = service.StoredFile{ID: uuid.New(), Name: cleanName(name), Mime: mime, Size: int64(len(data)), SHA256: sum[:], Key: uuid.NewString()}
	if mime == "text/plain" {
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return f, domain.ErrFileType
		}
		return f, s.store(f.Key, data)
	}
	if http.DetectContentType(data) != mime {
		return f, domain.ErrFileType
	}
	small, err := shrink(data)
	if err != nil {
		return f, err
	}
	key := f.Key + "p"
	f.PreviewKey = &key
	if err := s.store(key, small); err != nil {
		return f, err
	}
	return f, s.store(f.Key, data)
}

func (s *Store) store(key string, data []byte) error {
	if err := s.write(key, data); err != nil {
		return domain.ErrUnavailable.WithMessage("The file storage is not available")
	}
	return nil
}

// shrink redraws an image, so metadata and hidden payloads never reach a preview.
func shrink(data []byte) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, domain.ErrFileType
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return nil, domain.ErrTooLarge.WithMessage("The image is larger than 20 megapixels")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, domain.ErrFileType
	}
	w, h := cfg.Width, cfg.Height
	if m := max(w, h); m > preview {
		w, h = max(1, w*preview/m), max(1, h*preview/m)
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(out, out.Bounds(), img, img.Bounds(), draw.Over, nil)
	var b bytes.Buffer
	err = jpeg.Encode(&b, out, &jpeg.Options{Quality: 85})
	return b.Bytes(), err
}

func cleanName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || strings.ContainsRune(`/\:*?"<>|`, r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			return '_'
		}
		return r
	}, filepath.Base(name))
	if r := []rune(name); len(r) > 120 {
		ext := []rune(filepath.Ext(name))
		name = string(r[:120-len(ext)]) + string(ext)
	}
	return strings.TrimLeft(name, ".")
}
