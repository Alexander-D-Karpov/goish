package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.akarpov.ru/goish/internal/i18n"
)

//go:embed static
var staticFS embed.FS

//go:embed templates/*.html
var templateFS embed.FS

type asset struct {
	body, packed []byte
	kind         string
}

// Assets serves every file under a name with its content hash, so browsers may keep it forever.
type Assets struct {
	files   map[string]asset
	names   map[string]string
	imports string
}

var assetRef = regexp.MustCompile(`/assets/([\w./-]+)`)

func loadAssets() (*Assets, error) {
	a := &Assets{files: map[string]asset{}, names: map[string]string{}}
	raw := map[string][]byte{}
	err := fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := staticFS.ReadFile(p)
		raw[strings.TrimPrefix(p, "static/")] = b
		return err
	})
	if err != nil {
		return nil, err
	}
	words, err := json.Marshal(i18n.Russian())
	if err != nil {
		return nil, err
	}
	raw["js/ru.js"] = append(append([]byte("export default "), words...), ';')
	order := make([]string, 0, len(raw))
	for n := range raw {
		order = append(order, n)
	}
	// Styles go last because they mention fonts by their hashed names.
	slices.SortFunc(order, func(x, y string) int {
		cx, cy := strings.HasSuffix(x, ".css"), strings.HasSuffix(y, ".css")
		if cx != cy {
			if cx {
				return 1
			}
			return -1
		}
		return strings.Compare(x, y)
	})
	imports := map[string]string{}
	for _, n := range order {
		b := raw[n]
		if strings.HasSuffix(n, ".css") {
			b = assetRef.ReplaceAllFunc(b, func(m []byte) []byte { return []byte(a.URL(string(m[len("/assets/"):]))) })
		}
		a.add(n, b)
		if strings.HasSuffix(n, ".js") {
			imports["/js/"+path.Base(n)] = a.URL(n)
		}
	}
	m, err := json.Marshal(map[string]any{"imports": imports})
	a.imports = string(m)
	return a, err
}

func (a *Assets) add(name string, body []byte) {
	sum := sha256.Sum256(body)
	ext := path.Ext(name)
	hashed := strings.TrimSuffix(name, ext) + "." + hex.EncodeToString(sum[:5]) + ext
	kind := mime.TypeByExtension(ext)
	if ext == ".woff2" {
		kind = "font/woff2"
	}
	f := asset{body: body, kind: kind}
	if ext != ".woff2" && ext != ".png" {
		var z bytes.Buffer
		w, _ := gzip.NewWriterLevel(&z, gzip.BestCompression)
		_, _ = w.Write(body)
		_ = w.Close()
		f.packed = z.Bytes()
	}
	a.names[name], a.files[hashed] = hashed, f
}

func (a *Assets) URL(name string) string { return "/assets/" + a.names[name] }

func (a *Assets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f, ok := a.files[strings.TrimPrefix(r.URL.Path, "/assets/")]
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("Content-Type", f.kind)
	h.Set("X-Content-Type-Options", "nosniff")
	// The hashed URL handles normal navigation. Validators avoid transferring
	// the same resource again on explicit revalidation. Both encodings
	// represent the same content, so use a weak validator.
	h.Set("ETag", `W/"`+path.Base(r.URL.Path)+`"`)
	body := f.body
	if f.packed != nil {
		h.Set("Vary", "Accept-Encoding")
		if acceptsGzip(r.Header.Get("Accept-Encoding")) {
			h.Set("Content-Encoding", "gzip")
			body = f.packed
		}
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

func acceptsGzip(header string) bool {
	for item := range strings.SplitSeq(header, ",") {
		coding, q, _ := strings.Cut(strings.TrimSpace(item), ";")
		if strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			if q == "" {
				return true
			}
			_, value, _ := strings.Cut(q, "=")
			n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			return err == nil && n > 0 && n <= 1
		}
	}
	return false
}

func (a *Assets) raw(name string) []byte { return a.files[a.names[name]].body }
