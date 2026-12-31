package service_test

import (
	"errors"
	"os"
	"testing"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/testkit"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testkit.Clean()
	os.Exit(code)
}

func want(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want %s", code)
	}
	if e := domain.AsError(err); e.Code != code {
		t.Fatalf("error %s (%v), want %s", e.Code, err, code)
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		var e *domain.Error
		if errors.As(err, &e) {
			t.Fatalf("%s: %v %v %v", e.Code, err, e.Fields, e.Details)
		}
		t.Fatal(err)
	}
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T { t.Helper(); ok(t, err); return v }
}

func ptr[T any](v T) *T { return &v }
