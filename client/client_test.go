package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestWritesRepeatWithTheSameKey(t *testing.T) {
	var keys []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		if len(keys) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"unavailable","message":"later","retryable":true}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(IssueRef{Key: "AEGO-1"})
	}))
	defer s.Close()
	i, err := New(s.URL, "t").CreateIssue(t.Context(), "AEGO", CreateIssue{Title: "x"})
	if err != nil || i.Key != "AEGO-1" || len(keys) != 2 || keys[0] != keys[1] || keys[0] == "" {
		t.Fatal(i, err, keys)
	}
}

func TestConflictsAreNotRepeated(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("If-Match") != `"4"` || r.Header.Get("Authorization") != "Bearer t" {
			t.Error(r.Header)
		}
		w.WriteHeader(http.StatusPreconditionFailed)
		_, _ = w.Write([]byte(`{"error":{"code":"stale_version","message":"m"}}`))
	}))
	defer s.Close()
	_, err := New(s.URL, "t").UpdateIssue(t.Context(), "AEGO-1", 4, UpdateIssue{})
	if Code(err) != "stale_version" || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestIssuesWalkEveryPage(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") == "" {
			_, _ = w.Write([]byte(`{"items":[{"key":"A-1"},{"key":"A-2"}],"next_cursor":"n"}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"key":"A-3"}],"next_cursor":""}`))
	}))
	defer s.Close()
	var got []string
	for i, err := range New(s.URL, "t").Issues(context.Background(), url.Values{"assignee": {"me"}}) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, i.Key)
	}
	if len(got) != 3 || got[2] != "A-3" {
		t.Fatal(got)
	}
}
