package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func ts(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t
}

func strp(s string) *string { return &s }

func groupKeys(res domain.AggregateResult, key string) string {
	out := make([]string, 0, len(res.Rows))
	for _, r := range res.Rows {
		out = append(out, fmt.Sprintf("%v=%v", r.Group[key], r.Metrics["cnt"]))
	}
	return fmt.Sprint(out)
}

func runTimeBucketSuite(t *testing.T, newStore Factory) {
	t.Run("SystemTimeBuckets", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()
		agg := st.(ports.RecordAggregator)
		ls := st.(ports.RecordLister)

		must(t, st.SaveDataset(ctx, domain.Dataset{ID: "crm", Name: "CRM", EntityModel: json.RawMessage(aggSchema)}))

		type seed struct {
			id, tenant, owner, created, updated string
		}
		seeds := []seed{
			{"a1", "tA", "u1", "2026-12-27T23:59:59.999999999Z", "2026-11-30T23:59:59Z"}, // Sunday, ISO week of Dec 21
			{"a2", "tA", "u1", "2026-12-28T00:00:00Z", "2026-12-01T00:00:00Z"},           // Monday
			{"a3", "tA", "u2", "2026-12-31T12:00:00Z", "2026-12-31T23:59:59.5Z"},
			{"a4", "tA", "u1", "2026-12-31T23:59:59Z", "2027-01-01T00:00:00Z"},
			{"a5", "tA", "u2", "2027-01-01T00:00:00Z", "2027-01-01T00:00:00.25Z"},
			{"a6", "tA", "u1", "2027-01-01T00:00:00.5Z", "2027-01-03T23:59:59Z"}, // Sunday
			{"a7", "tA", "u1", "2027-01-04T00:00:00Z", "2027-02-01T00:00:00Z"},   // next Monday
			{"a8", "tA", "u2", "2027-01-31T23:59:59Z", "2027-02-15T10:00:00Z"},
			{"b1", "tB", "u1", "2026-12-31T00:00:00Z", "2026-12-31T00:00:00Z"},
			{"b2", "tB", "u1", "2027-01-01T05:00:00Z", "2027-01-01T05:00:00Z"},
		}
		snap := domain.Snapshot{
			SchemaVersion:     domain.SnapshotSchemaVersion,
			DatasetID:         "crm",
			EntityFingerprint: "3:0000000000000000",
			Collections:       map[string][]domain.Record{},
		}
		for _, s := range seeds {
			snap.Collections["deals"] = append(snap.Collections["deals"], domain.Record{
				ID: s.id, DatasetID: "crm", Collection: "deals", Version: 1,
				Data:      map[string]any{"tenant_id": s.tenant, "owner_id": s.owner, "stage": "open", "amount": 1},
				CreatedAt: ts(s.created), UpdatedAt: ts(s.updated),
			})
		}
		must(t, st.ApplySnapshot(domain.WithSyncMode(ctx, domain.SyncMirror), snap))

		tA := aggTenantCtx("tA")
		count := []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}}

		check := func(name string, c context.Context, spec domain.AggregateSpec, key, want string) {
			t.Helper()
			res, err := agg.Aggregate(c, "crm", "deals", spec)
			must(t, err)
			if got := groupKeys(res, key); got != want {
				t.Fatalf("%s: got %s want %s", name, got, want)
			}
		}

		day := domain.AggregateSpec{Groups: []domain.AggregateGroup{{Field: "$createdAt", Bucket: domain.BucketDay}}, Metrics: count}
		check("day", tA, day, "$createdAt", "[2026-12-27T00:00:00Z=1 2026-12-28T00:00:00Z=1 2026-12-31T00:00:00Z=2 2027-01-01T00:00:00Z=2 2027-01-04T00:00:00Z=1 2027-01-31T00:00:00Z=1]")

		week := domain.AggregateSpec{Groups: []domain.AggregateGroup{{Field: "$createdAt", Bucket: domain.BucketWeek, Alias: "wk"}}, Metrics: count}
		check("week", tA, week, "wk", "[2026-12-21T00:00:00Z=1 2026-12-28T00:00:00Z=5 2027-01-04T00:00:00Z=1 2027-01-25T00:00:00Z=1]")

		month := domain.AggregateSpec{Groups: []domain.AggregateGroup{{Field: "$createdAt", Bucket: domain.BucketMonth}}, Metrics: count}
		check("month", tA, month, "$createdAt", "[2026-12-01T00:00:00Z=4 2027-01-01T00:00:00Z=4]")

		umonth := domain.AggregateSpec{Groups: []domain.AggregateGroup{{Field: "$updatedAt", Bucket: domain.BucketMonth}}, Metrics: count}
		check("updated month", tA, umonth, "$updatedAt", "[2026-11-01T00:00:00Z=1 2026-12-01T00:00:00Z=2 2027-01-01T00:00:00Z=3 2027-02-01T00:00:00Z=2]")

		uweek := domain.AggregateSpec{Groups: []domain.AggregateGroup{{Field: "$updatedAt", Bucket: domain.BucketWeek}}, Metrics: count}
		check("updated week", tA, uweek, "$updatedAt", "[2026-11-30T00:00:00Z=2 2026-12-28T00:00:00Z=4 2027-02-01T00:00:00Z=1 2027-02-15T00:00:00Z=1]")

		// Tenant isolation: tB sees only its own rows.
		check("tenant B day", aggTenantCtx("tB"), day, "$createdAt", "[2026-12-31T00:00:00Z=1 2027-01-01T00:00:00Z=1]")

		// Restricted-role predicate combined with buckets, ordered by bucket desc with limit.
		restricted := domain.FilterOr(domain.FilterEq("owner_id", "u2"))
		check("restricted", tA, domain.AggregateSpec{
			Where:   &restricted,
			Groups:  []domain.AggregateGroup{{Field: "$createdAt", Bucket: domain.BucketDay, Alias: "d"}},
			Metrics: count,
			OrderBy: []domain.AggregateSort{{Field: "d", Desc: true}},
			Limit:   2,
		}, "d", "[2027-01-31T00:00:00Z=1 2027-01-01T00:00:00Z=1]")

		// Multi-key: entity field plus bucket.
		res, err := agg.Aggregate(tA, "crm", "deals", domain.AggregateSpec{
			GroupBy: []string{"owner_id"},
			Groups:  []domain.AggregateGroup{{Field: "$createdAt", Bucket: domain.BucketMonth, Alias: "m"}},
			Metrics: count,
		})
		must(t, err)
		got := ""
		for _, r := range res.Rows {
			got += fmt.Sprintf("%v/%v=%v ", r.Group["owner_id"], r.Group["m"], r.Metrics["cnt"])
		}
		if want := "u1/2026-12-01T00:00:00Z=3 u1/2027-01-01T00:00:00Z=2 u2/2026-12-01T00:00:00Z=1 u2/2027-01-01T00:00:00Z=2 "; got != want {
			t.Fatalf("owner+month: got %s want %s", got, want)
		}

		// Unbucketed system column grouping returns stored RFC3339Nano values.
		check("unbucketed", tA, domain.AggregateSpec{GroupBy: []string{"$createdAt"}, Metrics: count, Limit: 3}, "$createdAt",
			"[2026-12-27T23:59:59.999999999Z=1 2026-12-28T00:00:00Z=1 2026-12-31T12:00:00Z=1]")

		check("unbucketed updated chrono", tA, domain.AggregateSpec{GroupBy: []string{"$updatedAt"}, Metrics: count, OrderBy: []domain.AggregateSort{{Field: "$updatedAt"}}}, "$updatedAt",
			"[2026-11-30T23:59:59Z=1 2026-12-01T00:00:00Z=1 2026-12-31T23:59:59.5Z=1 2027-01-01T00:00:00Z=1 2027-01-01T00:00:00.25Z=1 2027-01-03T23:59:59Z=1 2027-02-01T00:00:00Z=1 2027-02-15T10:00:00Z=1]")

		// Empty set: grouped returns no rows.
		none := domain.FilterGte("$createdAt", "2030-01-01T00:00:00Z")
		empty, err := agg.Aggregate(tA, "crm", "deals", domain.AggregateSpec{Where: &none, Groups: day.Groups, Metrics: count})
		must(t, err)
		if len(empty.Rows) != 0 {
			t.Fatalf("expected no groups for empty set, got %+v", empty.Rows)
		}

		// Filters on system timestamp columns.
		listIDs := func(name string, preds ...domain.Filter) string {
			t.Helper()
			page, err := ls.ListRecordsQuery(tA, "crm", "deals", domain.ListQuery{Predicates: preds, OrderBy: []domain.SortField{{Field: "$createdAt"}}, Limit: 50})
			must(t, err)
			out := ""
			for _, r := range page.Records {
				out += r.ID + " "
			}
			return out
		}
		cases := []struct {
			name string
			pred domain.Filter
			want string
		}{
			{"gte midnight", domain.FilterGte("$createdAt", "2027-01-01T00:00:00Z"), "a5 a6 a7 a8 "},
			{"gt with fraction", domain.FilterGt("$createdAt", "2027-01-01T00:00:00Z"), "a6 a7 a8 "},
			{"lt fractional bound", domain.FilterLt("$createdAt", "2027-01-01T00:00:00.5Z"), "a1 a2 a3 a4 a5 "},
			{"lte offset bound", domain.FilterLte("$createdAt", "2027-01-01T03:00:00+03:00"), "a1 a2 a3 a4 a5 "},
			{"eq", domain.FilterEq("$createdAt", "2027-01-01T00:00:00.500Z"), "a6 "},
			{"ne", domain.FilterNe("$createdAt", "2026-12-28T00:00:00Z"), "a1 a3 a4 a5 a6 a7 a8 "},
			{"in", domain.FilterIn("$createdAt", "2026-12-28T00:00:00Z", "2027-01-04T00:00:00Z"), "a2 a7 "},
			{"range", domain.FilterRange("$createdAt", strp("2026-12-31T00:00:00Z"), strp("2027-01-01T00:00:00.5Z")), "a3 a4 a5 "},
			{"updated range", domain.FilterRange("$updatedAt", strp("2027-01-01T00:00:00Z"), strp("2027-02-01T00:00:00Z")), "a4 a5 a6 "},
			{"not isNull", domain.FilterNot(domain.FilterIsNull("$createdAt")), "a1 a2 a3 a4 a5 a6 a7 a8 "},
			{"isNull", domain.FilterIsNull("$createdAt"), ""},
		}
		for _, c := range cases {
			if got := listIDs(c.name, c.pred); got != c.want {
				t.Fatalf("filter %s: got %q want %q", c.name, got, c.want)
			}
		}

		// Aggregate Where on system column.
		rng := domain.FilterRange("$createdAt", strp("2026-12-28T00:00:00Z"), strp("2027-01-01T00:00:00Z"))
		check("where range", tA, domain.AggregateSpec{Where: &rng, Groups: week.Groups, Metrics: count}, "wk", "[2026-12-28T00:00:00Z=3]")

		// Top-N ordering by system columns, chronological despite fractional seconds.
		page, err := ls.ListRecordsQuery(tA, "crm", "deals", domain.ListQuery{OrderBy: []domain.SortField{{Field: "$createdAt", Desc: true}}, Limit: 4})
		must(t, err)
		got = ""
		for _, r := range page.Records {
			got += r.ID + " "
		}
		if got != "a8 a7 a6 a5 " {
			t.Fatalf("topN createdAt desc: got %q", got)
		}
		page, err = ls.ListRecordsQuery(tA, "crm", "deals", domain.ListQuery{OrderBy: []domain.SortField{{Field: "$updatedAt"}}, Offset: 1, Limit: 3})
		must(t, err)
		got = ""
		for _, r := range page.Records {
			got += r.ID + " "
		}
		if got != "a2 a3 a4 " {
			t.Fatalf("topN updatedAt asc offset: got %q", got)
		}

		// Validation.
		bad := []domain.AggregateSpec{
			{Groups: []domain.AggregateGroup{{Field: "$createdAt", Bucket: "hour"}}, Metrics: count},
			{Groups: []domain.AggregateGroup{{Field: "stage", Bucket: domain.BucketDay}}, Metrics: count},
			{Groups: []domain.AggregateGroup{{Field: "closed_on", Bucket: domain.BucketMonth}}, Metrics: count},
			{Groups: []domain.AggregateGroup{{Field: "nope", Bucket: domain.BucketDay}}, Metrics: count},
			{GroupBy: []string{"$createdAt"}, Groups: []domain.AggregateGroup{{Field: "$updatedAt", Alias: "$createdAt"}}, Metrics: count},
			{Groups: []domain.AggregateGroup{{Field: "$createdAt", Alias: "bad alias"}}, Metrics: count},
		}
		for i, spec := range bad {
			if _, err := agg.Aggregate(tA, "crm", "deals", spec); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("bad spec %d: expected ErrValidation, got %v", i, err)
			}
		}
		badPreds := []domain.Filter{
			domain.FilterGte("$createdAt", "yesterday"),
			domain.FilterEq("$createdAt", "2027-01-01"),
			domain.FilterContains("$updatedAt", "2027"),
			domain.FilterRange("$createdAt", strp("bad"), nil),
		}
		for i, p := range badPreds {
			if _, err := agg.Aggregate(tA, "crm", "deals", domain.AggregateSpec{Where: &p, Metrics: count}); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("bad predicate %d: expected ErrValidation, got %v", i, err)
			}
			if _, err := ls.ListRecordsQuery(tA, "crm", "deals", domain.ListQuery{Predicates: []domain.Filter{p}}); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("bad list predicate %d: expected ErrValidation, got %v", i, err)
			}
		}
	})
}
