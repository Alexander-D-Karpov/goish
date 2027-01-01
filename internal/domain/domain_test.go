package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestParseRef(t *testing.T) {
	base := "https://issues.akarpov.ru"
	for in, want := range map[string]string{
		"C-1": "C-1", "AEGO-123": "AEGO-123", "aego-123": "AEGO-123", "#AEGO-123": "AEGO-123", " 123 ": "123", "#7": "7",
		"https://issues.akarpov.ru/i/aego-5": "AEGO-5",
	} {
		if r, ok := ParseRef(in, base); !ok || r.String() != want {
			t.Errorf("ParseRef(%q) = %v, %v", in, r, ok)
		}
	}
	for _, in := range []string{"", "AEGO-0", "1-1", "https://evil.test/i/AEGO-1", "AEGO-12x", "99999999999"} {
		if r, ok := ParseRef(in, base); ok {
			t.Errorf("ParseRef(%q) accepted %v", in, r)
		}
	}
}

func TestFindRefs(t *testing.T) {
	text := "See AEGO-1, aego-2 and AEGO-1.\n`AEGO-3` ```\nAEGO-4\n``` [x](AEGO-5) me@AEGO-6.ru https://a.b/AEGO-7 x_AEGO-8 AEGO-9 TERN-10"
	var got []string
	for _, r := range FindRefs(text) {
		got = append(got, r.String())
	}
	if want := []string{"AEGO-1", "AEGO-2", "AEGO-9", "TERN-10"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestShorten(t *testing.T) {
	if s := Shorten(strings.Repeat("спрайты ", 60), 200); len([]rune(s)) > 200 || !strings.HasSuffix(s, "…") {
		t.Fatal(s)
	}
}

func TestOpt(t *testing.T) {
	var v struct {
		A, B, C Opt[int]
	}
	if err := json.Unmarshal([]byte(`{"A":1,"B":null}`), &v); err != nil {
		t.Fatal(err)
	}
	if !v.A.Set || *v.A.Value != 1 || !v.B.Set || v.B.Value != nil || v.C.Set {
		t.Fatalf("%+v", v)
	}
}

func TestEstimate(t *testing.T) {
	if (&Estimate{Min: 10, Likely: 5, Max: 20}).Validate() == nil {
		t.Fatal("reversed range accepted")
	}
	if err := (&Estimate{Min: 120, Likely: 180, Max: 300}).Validate(); err != nil {
		t.Fatal(err)
	}
}
