package main

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// filesCommand streams attachments, because the container has no shell and no tar.
func filesCommand(_ context.Context, args []string) error {
	root, err := os.OpenRoot(env("GOISH_DATA", "data"))
	if err != nil {
		return err
	}
	defer root.Close()
	switch {
	case len(args) == 1 && args[0] == "export":
		return exportFiles(root, os.Stdout)
	case len(args) == 2 && args[0] == "import" && args[1] == "--yes":
		return importFiles(root, os.Stdin)
	}
	return errors.New("use files export > files.tar or files import --yes < files.tar")
}

func exportFiles(root *os.Root, out io.Writer) error {
	w := tar.NewWriter(out)
	err := fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if err := w.WriteHeader(&tar.Header{Name: p, Mode: 0o640, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
			return err
		}
		f, err := root.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(w, f)
		return err
	})
	if err != nil {
		return err
	}
	return w.Close()
}

func importFiles(root *os.Root, in io.Reader) error {
	old, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, d := range old {
		if err := root.RemoveAll(d.Name()); err != nil {
			return err
		}
	}
	r := tar.NewReader(in)
	for {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := importFile(root, h, r); err != nil {
			return fmt.Errorf("%s: %w", h.Name, err)
		}
	}
}

func importFile(root *os.Root, h *tar.Header, r io.Reader) error {
	if h.Typeflag != tar.TypeReg {
		return errors.New("only plain files are allowed")
	}
	if err := root.MkdirAll(filepath.Dir(h.Name), 0o750); err != nil {
		return err
	}
	f, err := root.OpenFile(h.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(f, r, h.Size); err != nil {
		return errors.Join(err, f.Close())
	}
	return f.Close()
}

// noteBackup tells metrics when the last good copy was made.
func noteBackup(context.Context, []string) error {
	path := filepath.Join(env("GOISH_DATA", "data"), "last-backup")
	return os.WriteFile(path, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600)
}

// endAccess closes every session and token, a restored copy may hold ones that were already revoked.
func endAccess(ctx context.Context, args []string) error {
	if len(args) != 1 || args[0] != "--yes" {
		return errors.New("this signs everyone out and revokes every token, repeat with --yes")
	}
	a, err := open(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	return a.Service.EndAccess(ctx)
}
