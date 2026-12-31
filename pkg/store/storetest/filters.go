package storetest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func ptr(s string) *string { return &s }

// fullwidth converts English letters to non-ASCII Unicode to exercise case-insensitive matching.
func fullwidth(s string) string {
	return strings.Map(func(r rune) rune {
		if ('A' <= r && r <= 'Z') || ('a' <= r && r <= 'z') {
			return r + 0xFEE0
		}
		return r
	}, s)
}

func runFilterSuite(t *testing.T, newStore Factory) {
	t.Run("ListFilters", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()
		ls := st.(ports.RecordLister)
		must(t, st.SaveDataset(ctx, domain.Dataset{ID: "flt", Name: "flt"}))
		rows := []domain.Record{
			{ID: "a", Data: map[string]any{"title": "Red Shirt", "status": "open", "tags": []any{"sale", "new"}, "price": 9.0, "day": "2026-01-01", "team_id": "a"}},
			{ID: "b", Data: map[string]any{"title": "blue shirt", "status": "closed", "tags": []any{"old"}, "price": 10.0, "day": "2026-01-15", "team_id": "b"}},
			{ID: "c", Data: map[string]any{"title": fullwidth("HELLO WORLD"), "status": "open", "tags": []any{"sale"}, "price": 20.0, "day": "2026-02-01", "team_id": "a"}},
			{ID: "d", Data: map[string]any{"title": "100% cotton_x", "status": "new", "tags": []any{}, "price": 15.0, "day": "2026-01-31", "team_id": "a"}},
			{ID: "e", Data: map[string]any{"title": "plain", "status": "open", "price": 10.0, "day": "2026-03-01", "team_id": "a"}},
		}
		for _, rec := range rows {
			rec.DatasetID = "flt"
			rec.Collection = "items"
			_, err := st.CreateRecord(ctx, rec)
			must(t, err)
		}
		list := func(ctx context.Context, lq domain.ListQuery) string {
			page, err := ls.ListRecordsQuery(ctx, "flt", "items", lq)
			must(t, err)
			return ids(page.Records)
		}
		if got := list(ctx, domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title", Value: "SHIRT"}}}); got != "[a b]" {
			t.Fatalf("contains: %s", got)
		}
		if got := list(ctx, domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title", Value: fullwidth("hello")}}}); got != "[c]" {
			t.Fatalf("unicode contains: %s", got)
		}
		if got := list(ctx, domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title", Value: "%"}}}); got != "[d]" {
			t.Fatalf("literal percent: %s", got)
		}
		if got := list(ctx, domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title", Value: "_"}}}); got != "[d]" {
			t.Fatalf("literal underscore: %s", got)
		}
		if got := list(ctx, domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpIn, Field: "status", Values: []string{"closed", "new"}}}}); got != "[b d]" {
			t.Fatalf("in: %s", got)
		}
		if got := list(ctx, domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpHasAny, Field: "tags", Values: []string{"sale"}}}}); got != "[a c]" {
			t.Fatalf("hasAny: %s", got)
		}
		if got := list(ctx, domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpRange, Field: "price", From: ptr("10"), To: ptr("20")}}}); got != "[b d e]" {
			t.Fatalf("numeric range: %s", got)
		}
		if got := list(ctx, domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpRange, Field: "day", From: ptr("2026-01-15"), To: ptr("2026-02-01")}}}); got != "[b d]" {
			t.Fatalf("date range: %s", got)
		}
		if got := list(ctx, domain.ListQuery{Filters: []domain.Eq{{Field: "status", Value: "open"}}, Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title", Value: "shirt"}}}); got != "[a]" {
			t.Fatalf("eq plus contains: %s", got)
		}
		page, err := ls.ListRecordsQuery(ctx, "flt", "items", domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title", Value: "shirt"}}, Limit: 1})
		must(t, err)
		if ids(page.Records) != "[a]" || page.NextCursor == "" {
			t.Fatalf("page1: %s %q", ids(page.Records), page.NextCursor)
		}
		page, err = ls.ListRecordsQuery(ctx, "flt", "items", domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title", Value: "shirt"}}, Limit: 1, Cursor: page.NextCursor})
		must(t, err)
		if ids(page.Records) != "[b]" || page.NextCursor != "" {
			t.Fatalf("page2: %s %q", ids(page.Records), page.NextCursor)
		}
		if got := list(tenantCtx("a"), domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpIn, Field: "status", Values: []string{"open", "closed"}}}}); got != "[a c e]" {
			t.Fatalf("tenant filter: %s", got)
		}

		if got := list(ctx, domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title", Value: "hello"}}}); got != "[]" {
			t.Fatalf("fullwidth and ASCII letters are distinct: %s", got)
		}
		if _, err := ls.ListRecordsQuery(ctx, "flt", "items", domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title') OR 1=1 --", Value: "x"}}}); err == nil {
			t.Fatal("unsafe field accepted")
		}
		strict := domain.WithTenantScope(ctx, domain.TenantScope{ID: "a", DisableDefaultField: true, Strict: true})
		if _, err := ls.ListRecordsQuery(strict, "flt", "items", domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title", Value: "shirt"}}}); !errors.Is(err, domain.ErrTenantUnconfigured) {
			t.Fatalf("strict mode: %v", err)
		}
		if _, err := ls.ListRecordsQuery(ctx, "flt", "items", domain.ListQuery{Predicates: []domain.Filter{{Op: "nope", Field: "title"}}}); err == nil {
			t.Fatal("unknown op accepted")
		}
	})
}
