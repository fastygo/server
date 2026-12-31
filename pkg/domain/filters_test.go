package domain_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
)

func TestDecodeListQueryOperators(t *testing.T) {
	lq, err := domain.DecodeListQuery([]byte(`{"filters":[{"field":"kind","value":"x"},{"op":"eq","field":"status","value":"open"},{"op":"contains","field":"title","value":"Shirt"},{"op":"in","field":"status","values":["open",1]},{"op":"hasAny","field":"tags","values":["sale"]},{"op":"range","field":"price","from":10,"to":20}],"limit":2,"cursor":"abc"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(lq.Filters) != 2 || lq.Filters[0] != (domain.Eq{Field: "kind", Value: "x"}) || lq.Limit != 2 || lq.Cursor != "abc" {
		t.Fatalf("decoded: %+v", lq)
	}
	if len(lq.Predicates) != 4 || lq.Predicates[3].From == nil || *lq.Predicates[3].From != "10" || *lq.Predicates[3].To != "20" {
		t.Fatalf("predicates: %+v", lq.Predicates)
	}
	if lq.Predicates[1].Values[1] != "1" {
		t.Fatalf("numeric in value: %+v", lq.Predicates[1])
	}
	raw, err := json.Marshal(lq)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Filters []map[string]any `json:"filters"`
	}
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if _, ok := back.Filters[0]["op"]; ok {
		t.Fatalf("equality gained op: %s", raw)
	}
	if back.Filters[2]["op"] != "contains" {
		t.Fatalf("contains shape: %s", raw)
	}
	if _, err := domain.DecodeListQuery([]byte(`{"filters":[{"op":"nope","field":"title"}]}`)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("unknown op: %v", err)
	}
	empty := domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpIn, Field: "status"}}}
	if err := empty.ValidateFilters(); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("empty in: %v", err)
	}
}
