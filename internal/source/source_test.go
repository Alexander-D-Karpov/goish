package source

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

func pack(t *testing.T, files map[string]string) *snapshot {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for name, body := range files {
		if err := w.WriteHeader(&tar.Header{Name: "repo/" + name, Typeflag: tar.TypeReg, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	_, _ = w.Close(), z.Close()
	s, err := unpack(&b)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCodeStaysInsideItsFolders(t *testing.T) {
	s := pack(t, map[string]string{
		"app/main.go": "package main\nfunc Upload() {}\n", "app/store/disk.go": "package store\nvar password = \"hunter2hunter2\"\n", "appendix/x.go": "package x\nfunc Upload() {}\n",
		"private/plan.go": "package plan\nfunc Upload() {}\n", ".env": "A=1", "app/id_rsa.txt": "key", "app/node_modules/a.js": "Upload", "app/image.go": "\x00\x01", "app/ci.yaml": "token: abcdefgh1234\nname: x\n",
	})
	c := &Code{SHA: "a", dirs: []string{"/app/"}, snap: s}
	if got := strings.Join(c.List("", 50), " "); got != "app/" {
		t.Fatal(got)
	}
	if got := strings.Join(c.List("app", 50), " "); got != "app/ci.yaml app/main.go app/store/" {
		t.Fatal(got)
	}
	if m := c.Search("upload", "", 10); len(m) != 1 || m[0].Path != "app/main.go" || m[0].Line != 2 {
		t.Fatalf("%+v", m)
	}
	if m := c.Search("Upload(", "", 10); len(m) != 1 {
		t.Fatal("a broken expression works as plain text", m)
	}
	for _, closed := range []string{"private/plan.go", "../private/plan.go", "app/../private/plan.go", "appendix/x.go", ".env", "app/id_rsa.txt", "app/image.go"} {
		if _, ok := c.Read(closed, 1, 5, 10); ok {
			t.Errorf("%s is readable", closed)
		}
	}
	for _, name := range []string{"app/store/disk.go", "app/ci.yaml"} {
		if f, ok := c.Read(name, 0, 0, 10); !ok || strings.Contains(f.Text, "hunter2") || strings.Contains(f.Text, "abcdefgh") || !strings.Contains(f.Text, "hidden") {
			t.Errorf("%s: %+v", name, f)
		}
	}
	if f, _ := c.Read("app/main.go", 500, 900, 10); f.Start != 2 || f.End != 2 {
		t.Fatalf("%+v", f)
	}
	diff := c.Patch("diff --git a/private/plan.go b/private/plan.go\n+NIGHTFALL\ndiff --git a/app/main.go b/app/main.go\n+ok\n", 1000)
	if strings.Contains(diff, "NIGHTFALL") || !strings.Contains(diff, "+ok") {
		t.Fatal(diff)
	}
}
