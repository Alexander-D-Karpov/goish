package files

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"go.akarpov.ru/goish/internal/domain"
)

func TestT35Uploads(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 40, 20))); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ name, data, code string }{
		{"ok.png", pic.String(), ""}, {"ok.log", "привет\n", ""}, {"bad.svg", "<svg/>", "file_type"}, {"bad.html", "<b>", "file_type"}, {"fake.png", "<script>", "file_type"},
		{"broken.png", pic.String()[:20], "file_type"}, {"binary.txt", "a\x00b", "file_type"}, {"latin.txt", "\xff\xfe", "file_type"}, {"big.txt", strings.Repeat("a", MaxFile+1), "too_large"}, {"pic.jpg", pic.String(), "file_type"},
	} {
		f, err := s.Save(t.Context(), row.name, strings.NewReader(row.data))
		if row.code == "" {
			if err != nil {
				t.Errorf("%s: %v", row.name, err)
				continue
			}
			r, err := s.Read(f.Key)
			if err != nil {
				t.Fatal(err)
			}
			r.Close()
			continue
		}
		if err == nil || domain.AsError(err).Code != row.code {
			t.Errorf("%s: %v", row.name, err)
		}
	}
	if _, err := s.Read("../../../../../../etc/passwd-0123456789"); err == nil {
		t.Fatal("path escape")
	}
	if n := cleanName("../../a\u202egnp.exe"); strings.ContainsAny(n, "/\u202e") {
		t.Fatal(n)
	}
}
