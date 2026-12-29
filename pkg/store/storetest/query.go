package storetest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func runQuerySuite(t *testing.T, newStore Factory) {
	t.Run("QueryPagination", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()
		qs, ok := st.(ports.QueryStore)
		if !ok {
			t.Fatal("store does not implement QueryStore")
		}
		if _, err := qs.QueryRecords(ctx, "none", "items", domain.Query{}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("missing dataset: %v", err)
		}
		must(t, st.SaveDataset(ctx, domain.Dataset{ID: "qs", Name: "qs"}))
		ids := []string{"a", "b", "c", "d", "e"}
		for i, id := range ids {
			_, err := st.CreateRecord(ctx, domain.Record{ID: id, DatasetID: "qs", Collection: "items",
				Data: map[string]any{"kind": []string{"x", "y"}[i%2], "n": i, "on": i%2 == 0, "obj": map[string]any{}}})
			must(t, err)
		}
		var got []string
		cursor := ""
		for {
			page, err := qs.QueryRecords(ctx, "qs", "items", domain.Query{Limit: 2, Cursor: cursor})
			must(t, err)
			for _, r := range page.Records {
				got = append(got, r.ID)
			}
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(ids) {
			t.Fatalf("order %v", got)
		}
		count := func(filter map[string]string) int {
			page, err := qs.QueryRecords(ctx, "qs", "items", domain.Query{Filter: filter})
			must(t, err)
			return len(page.Records)
		}
		for _, indexed := range []bool{false, true} {
			if indexed {
				is := st.(ports.IndexStore)
				must(t, is.EnsureIndex(ctx, "qs", domain.FieldIndex("items", "kind")))
				must(t, is.EnsureIndex(ctx, "qs", domain.FieldIndex("items", "n")))
			}
			for _, c := range []struct {
				f    map[string]string
				want int
			}{
				{map[string]string{"kind": "x"}, 3},
				{map[string]string{"kind": "X"}, 0},
				{map[string]string{"kind": ""}, 0},
				{map[string]string{"n": "3"}, 1},
				{map[string]string{"on": "true"}, 3},
				{map[string]string{"on": "false", "kind": "y"}, 2},
				{map[string]string{"obj": "{}"}, 0},
				{map[string]string{"missing": "1"}, 0},
			} {
				if n := count(c.f); n != c.want {
					t.Fatalf("indexed=%v %v: got %d want %d", indexed, c.f, n, c.want)
				}
			}
		}
		for _, bad := range []domain.Query{{Limit: -1}, {Limit: domain.MaxPageSize + 1}, {Cursor: "!!"}, {Filter: map[string]string{"": "x"}}} {
			if _, err := qs.QueryRecords(ctx, "qs", "items", bad); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("accepted %+v: %v", bad, err)
			}
		}
	})
}
