package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/fastygo/server/pkg/domain"
)

func TestIndexValues(t *testing.T) {
	for _, c := range []struct {
		in   any
		want string
		ok   bool
	}{
		{nil, "", false}, {"", "", false}, {"x", "x", true}, {true, "true", true},
		{1.5, "1.5", true}, {float32(2), "2", true}, {3, "3", true}, {json.Number("4"), "4", true},
		{[]int{1}, "", false},
	} {
		got, ok := domain.IndexValue(c.in)
		if got != c.want || ok != c.ok {
			t.Fatalf("%v: %q %v", c.in, got, ok)
		}
	}
	if domain.NormalizeValue(domain.NormalizePath, " About/ ") != "/about" || domain.NormalizeValue("", "A") != "A" {
		t.Fatal("normalize")
	}
	spec := domain.IndexSpec{Name: "i", Collection: "c", Fields: []string{"f"}, Normalize: map[string]string{"f": domain.NormalizeLower}}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, ok := spec.LookupKey(); ok {
		t.Fatal("arity")
	}
	blank, ok := spec.Key(map[string]any{"f": "  "})
	empty, emptyOK := spec.Key(map[string]any{"f": ""})
	if !ok || !emptyOK || blank != empty {
		t.Fatal("blank and empty values must normalize to the same index key")
	}
	if _, ok := spec.Key(map[string]any{"f": nil}); ok {
		t.Fatal("null")
	}
	if _, ok := spec.Key(map[string]any{}); ok {
		t.Fatal("missing")
	}
	for _, bad := range []domain.IndexSpec{{}, {Name: "i", Collection: "c", Fields: []string{""}},
		{Name: "i", Collection: "c", Fields: []string{"f"}, Normalize: map[string]string{"f": "?"}}} {
		if bad.Validate() == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
