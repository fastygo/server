package domain_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
)

func TestFilterTreeValidateAndMatch(t *testing.T) {
	p := domain.FilterAnd(
		domain.FilterOr(domain.FilterEq("owner", "u1"), domain.FilterIn("group", "g1", "g2")),
		domain.FilterNot(domain.FilterIsNull("amount")),
		domain.FilterGte("amount", "10"),
		domain.FilterLt("amount", "100"),
		domain.FilterNe("status", "deleted"),
	)
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	fields := p.Fields()
	if len(fields) != 4 {
		t.Fatalf("expected 4 unique fields, got %v", fields)
	}
	if !p.Matches(map[string]any{"owner": "u1", "amount": 50.0, "status": "open"}) {
		t.Fatal("expected match")
	}
	if p.Matches(map[string]any{"owner": "u1", "amount": nil, "status": "open"}) {
		t.Fatal("expected non-match for null amount")
	}
	if p.Matches(map[string]any{"owner": "u1", "amount": 50.0, "status": "deleted"}) {
		t.Fatal("expected non-match for deleted status")
	}
	if p.Matches(map[string]any{"owner": "u2", "group": "g3", "amount": 50.0, "status": "open"}) {
		t.Fatal("expected non-match for wrong owner/group")
	}

	// Invalid predicates.
	bad := []domain.Filter{
		domain.FilterAnd(),
		domain.FilterOr(),
		{Op: domain.OpNot},
		{Op: domain.OpAnd, Field: "x", Children: []domain.Filter{domain.FilterEq("a", "1")}},
		{Op: domain.OpLt, Field: "a", Value: ""},
		{Op: "bogus", Field: "a"},
		domain.FilterEq("bad field!", "1"),
	}
	for i, bf := range bad {
		if err := bf.Validate(); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("bad[%d]: expected ErrValidation, got %v", i, err)
		}
	}
}

func TestDecodeListQueryWithBooleanTreeAndOrderBy(t *testing.T) {
	lq := domain.ListQuery{
		Filters: []domain.Eq{{Field: "stage", Value: "open"}},
		Predicates: []domain.Filter{
			domain.FilterOr(domain.FilterEq("owner", "u1"), domain.FilterNot(domain.FilterIsNull("assignee"))),
		},
		OrderBy: []domain.SortField{{Field: "amount", Desc: true}},
		Offset:  5,
		Limit:   20,
	}
	raw, err := json.Marshal(lq)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	decoded, err := domain.DecodeListQuery(raw)
	if err != nil {
		t.Fatalf("DecodeListQuery: %v", err)
	}
	if len(decoded.OrderBy) != 1 || decoded.OrderBy[0].Field != "amount" || !decoded.OrderBy[0].Desc || decoded.Offset != 5 || decoded.Limit != 20 {
		t.Fatalf("unexpected decoded query: %+v", decoded)
	}
	if err := decoded.ValidateFilters(); err != nil {
		t.Fatalf("ValidateFilters: %v", err)
	}
}

func TestAggregateSpecValidate(t *testing.T) {
	valid := domain.AggregateSpec{
		GroupBy: []string{"stage"},
		Metrics: []domain.AggregateMetric{
			{Alias: "cnt", Op: domain.AggCount},
			{Alias: "sum_amt", Op: domain.AggSum, Field: "amount"},
		},
		OrderBy: []domain.AggregateSort{{Field: "sum_amt", Desc: true}},
		Limit:   50,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid spec, got %v", err)
	}
	if valid.NormalizedLimit() != 50 {
		t.Fatalf("expected limit 50, got %d", valid.NormalizedLimit())
	}
	if (domain.AggregateSpec{}).NormalizedLimit() != domain.DefaultAggregateGroupLimit {
		t.Fatal("expected default group limit")
	}
}
