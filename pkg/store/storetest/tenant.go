package storetest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func tenantCtx(id string) context.Context {
	return domain.WithTenantScope(context.Background(), domain.TenantScope{ID: id, Field: "team_id"})
}

func ids(rows []domain.Record) string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return fmt.Sprint(out)
}

func runTenantSuite(t *testing.T, newStore Factory) {
	t.Run("TenantIsolation", func(t *testing.T) {
		st := newStore(t)
		defer st.Close()
		bg := context.Background()
		must(t, st.SaveDataset(bg, domain.Dataset{ID: "tn", Name: "tn"}))
		seed := []struct{ id, team, kind string }{
			{"a1", "a", "x"}, {"a2", "a", "y"}, {"a3", "a", "x"},
			{"b1", "b", "x"}, {"b2", "b", "x"},
			{"n1", "", "x"},
		}
		for _, s := range seed {
			data := map[string]any{"kind": s.kind}
			if s.team != "" {
				data["team_id"] = s.team
			}
			_, err := st.CreateRecord(bg, domain.Record{ID: s.id, DatasetID: "tn", Collection: "items", Data: data})
			must(t, err)
		}
		a, b := tenantCtx("a"), tenantCtx("b")

		rows, err := st.ListRecords(a, "tn", "items")
		must(t, err)
		if ids(rows) != "[a1 a2 a3]" {
			t.Fatalf("tenant a list: %s", ids(rows))
		}
		rows, err = st.ListRecords(bg, "tn", "items")
		must(t, err)
		if len(rows) != 6 {
			t.Fatalf("unscoped list: %s", ids(rows))
		}

		_, errA := st.GetRecord(a, "tn", "items", "b1")
		_, errMissing := st.GetRecord(a, "tn", "items", "nope")
		if !errors.Is(errA, domain.ErrNotFound) || !errors.Is(errMissing, domain.ErrNotFound) {
			t.Fatalf("other tenant %v missing %v", errA, errMissing)
		}
		if _, err := st.GetRecord(a, "tn", "items", "n1"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("record without tenant field visible: %v", err)
		}
		if _, err := st.GetRecord(a, "tn", "items", "a1"); err != nil {
			t.Fatalf("own record: %v", err)
		}

		_, err = st.UpdateRecord(a, domain.Record{ID: "b1", DatasetID: "tn", Collection: "items", Version: 1, Data: map[string]any{"team_id": "b", "kind": "z"}}, 1)
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("update other tenant: %v", err)
		}
		_, err = st.UpdateRecord(a, domain.Record{ID: "a1", DatasetID: "tn", Collection: "items", Version: 1, Data: map[string]any{"team_id": "b", "kind": "x"}}, 1)
		if !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("tenant change accepted: %v", err)
		}
		_, err = st.UpdateRecord(a, domain.Record{ID: "a1", DatasetID: "tn", Collection: "items", Version: 1, Data: map[string]any{"kind": "x"}}, 1)
		if !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("tenant removal accepted: %v", err)
		}
		up, err := st.UpdateRecord(a, domain.Record{ID: "a1", DatasetID: "tn", Collection: "items", Version: 1, Data: map[string]any{"team_id": "a", "kind": "z"}}, 1)
		if err != nil || up.Version != 2 {
			t.Fatalf("own update: %+v %v", up, err)
		}

		if _, err := st.DeleteRecord(a, "tn", "items", "b2"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("delete other tenant: %v", err)
		}
		if _, err := st.GetRecord(b, "tn", "items", "b2"); err != nil {
			t.Fatalf("b2 deleted across tenants: %v", err)
		}
		if _, err := st.DeleteRecord(a, "tn", "items", "a3"); err != nil {
			t.Fatalf("own delete: %v", err)
		}

		// Creates under a tenant scope are stamped and cannot name another tenant.
		rec, err := st.CreateRecord(a, domain.Record{ID: "a4", DatasetID: "tn", Collection: "items", Data: map[string]any{"kind": "x"}})
		if err != nil || rec.Data["team_id"] != "a" {
			t.Fatalf("stamp: %+v %v", rec.Data, err)
		}
		if _, err := st.CreateRecord(a, domain.Record{ID: "a5", DatasetID: "tn", Collection: "items", Data: map[string]any{"team_id": "b"}}); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("foreign tenant stamp accepted: %v", err)
		}

		if qs, ok := st.(ports.QueryStore); ok {
			page, err := qs.QueryRecords(b, "tn", "items", domain.Query{Filter: map[string]string{"kind": "x"}})
			must(t, err)
			if ids(page.Records) != "[b1 b2]" {
				t.Fatalf("tenant b query: %s", ids(page.Records))
			}
		}
		if is, ok := st.(ports.IndexStore); ok {
			must(t, is.EnsureIndex(bg, "tn", domain.FieldIndex("items", "kind")))
			key, _ := domain.FieldIndex("items", "kind").LookupKey("x")
			rows, err := is.LookupIndex(b, "tn", "items", domain.FieldIndexName("kind"), key)
			must(t, err)
			if ids(rows) != "[b1 b2]" {
				t.Fatalf("tenant b index lookup: %s", ids(rows))
			}
		}
	})
}

func runListQuerySuite(t *testing.T, newStore Factory) {
	t.Run("ListQuery", func(t *testing.T) {
		st := newStore(t)
		defer st.Close()
		ls, ok := st.(ports.RecordLister)
		if !ok {
			t.Fatal("store does not implement RecordLister")
		}
		bg := context.Background()
		must(t, st.SaveDataset(bg, domain.Dataset{ID: "lq", Name: "lq"}))
		for i := 0; i < 9; i++ {
			team := "a"
			if i%3 == 2 {
				team = "b"
			}
			kind := "x"
			if i%2 == 1 {
				kind = "y"
			}
			_, err := st.CreateRecord(bg, domain.Record{ID: fmt.Sprintf("r%d", i), DatasetID: "lq", Collection: "items",
				Data: map[string]any{"team_id": team, "kind": kind}})
			must(t, err)
		}
		all, err := ls.ListRecordsQuery(bg, "lq", "items", domain.ListQuery{})
		must(t, err)
		if len(all.Records) != 9 || all.NextCursor != "" {
			t.Fatalf("unlimited list: %d %q", len(all.Records), all.NextCursor)
		}
		walk := func(ctx context.Context, lq domain.ListQuery) string {
			var got []domain.Record
			for n := 0; ; n++ {
				if n > 20 {
					t.Fatal("pagination did not terminate")
				}
				page, err := ls.ListRecordsQuery(ctx, "lq", "items", lq)
				must(t, err)
				if len(page.Records) > lq.Limit {
					t.Fatalf("page larger than limit: %d", len(page.Records))
				}
				got = append(got, page.Records...)
				if lq.Cursor = page.NextCursor; lq.Cursor == "" {
					return ids(got)
				}
			}
		}
		// kind=x: r0 r2 r4 r6 r8; tenant a removes r2 and r8.
		if got := walk(bg, domain.ListQuery{Filters: []domain.Eq{{Field: "kind", Value: "x"}}, Limit: 2}); got != "[r0 r2 r4 r6 r8]" {
			t.Fatalf("filtered walk: %s", got)
		}
		if got := walk(tenantCtx("a"), domain.ListQuery{Filters: []domain.Eq{{Field: "kind", Value: "x"}}, Limit: 2}); got != "[r0 r4 r6]" {
			t.Fatalf("tenant filtered walk: %s", got)
		}
		if got := walk(tenantCtx("b"), domain.ListQuery{Limit: 1}); got != "[r2 r5 r8]" {
			t.Fatalf("tenant walk: %s", got)
		}
		page, err := ls.ListRecordsQuery(bg, "lq", "items", domain.ListQuery{Filters: []domain.Eq{{Field: "kind", Value: "x"}, {Field: "kind", Value: "y"}}})
		must(t, err)
		if len(page.Records) != 0 {
			t.Fatalf("conflicting filters matched: %s", ids(page.Records))
		}
		for _, bad := range []domain.ListQuery{{Limit: -1}, {Limit: domain.MaxPageSize + 1}, {Cursor: "!!"}, {Filters: []domain.Eq{{Value: "x"}}}} {
			if _, err := ls.ListRecordsQuery(bg, "lq", "items", bad); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("accepted %+v: %v", bad, err)
			}
		}
		if _, err := ls.ListRecordsQuery(bg, "missing", "items", domain.ListQuery{}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("missing dataset: %v", err)
		}
	})
}
