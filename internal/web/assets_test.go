package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAssetValidation(t *testing.T) {
	a, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /assets/", a)
	(&Web{assets: a}).statics(mux)
	fetch := func(path, enc, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept-Encoding", enc)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	for _, name := range []string{"js/core.js", "css/app.css", "fonts/golos-latin.woff2", "img/icon.svg", "/sw.js", "/manifest.webmanifest"} {
		path := name
		policy := "no-cache"
		if !strings.HasPrefix(name, "/") {
			path = a.URL(name)
			policy = "immutable"
		}
		first := fetch(path, "gzip", "")
		tag := first.Header().Get("ETag")
		if tag == "" || first.Code != 200 || !strings.Contains(first.Header().Get("Cache-Control"), policy) {
			t.Fatal(path, first.Code, first.Header())
		}
		if next := fetch(path, "gzip", tag); next.Code != 304 || next.Body.Len() != 0 || next.Header().Get("ETag") != tag {
			t.Fatal(path, next.Code)
		}
		if fresh := fetch(path, "gzip;q=0", `"older"`); fresh.Code != 200 || fresh.Header().Get("Content-Encoding") != "" {
			t.Fatal(path, fresh.Code)
		}
	}
	missing := fetch("/assets/css/app.bad.css", "gzip", "")
	if missing.Code != 404 || missing.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(missing.Code, missing.Header())
	}
	var m struct{ Imports map[string]string }
	if err = json.Unmarshal([]byte(a.imports), &m); err != nil {
		t.Fatal(err)
	}
	if m.Imports["/js/core.js"] != a.URL("js/core.js") || !strings.Contains(string(a.raw("css/app.css")), a.URL("fonts/mono-latin.woff2")) {
		t.Fatal("dependency URL differs from preload")
	}
}
