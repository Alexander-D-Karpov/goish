package codex

import (
	"context"
	"os"
	"testing"
)

func TestSearchResults(t *testing.T) {
	for _, q := range []string{"https://example.com", "x@host.com", "10.0.0.1", "key=foo", "INF-123 private", "sensitive\nquery"} {
		if SearchQuery(q) {
			t.Fatalf("unsafe query %q", q)
		}
	}
	if !SearchQuery("Go ServeMux official documentation") {
		t.Fatal("expected a technical query")
	}
	got, err := parseHits([]byte("event: message\ndata: " + `{"result":{"content":[{"text":"Title: Docs\nURL: https://go.dev/doc/\nHello\nTitle: Bad\nURL: https://abc@localhost/\nText"}]}}`))
	if err != nil || len(got) != 1 || got[0].URL != "https://go.dev/doc/" {
		t.Fatalf("hits %+v, %v", got, err)
	}
}
func TestSearchRemote(t *testing.T) {
	if os.Getenv("GOISH_TEST_EXA") != "1" {
		t.Skip("needs a live search service")
	}
	h, err := webSearch(context.Background(), "Go ServeMux official documentation")
	if err != nil {
		t.Fatal(err)
	}
	t.Log(h[0].URL)
}
