package postgres_test

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/postgres"
)

const pgBenchSchema = `{
	"$schema": "urn:smarty-cab:entity:3",
	"version": 3,
	"name": "crm",
	"collections": [
		{
			"name": "deals",
			"fields": [
				{"name": "tenant_id", "type": "string", "required": true},
				{"name": "owner_id", "type": "string"},
				{"name": "assignee_id", "type": "string"},
				{"name": "group_id", "type": "string"},
				{"name": "stage", "type": "string"},
				{"name": "amount", "type": "integer"}
			]
		}
	]
}`

func BenchmarkPostgresAggregate100k(b *testing.B) {
	dsn := os.Getenv("FASTYGO_TEST_POSTGRES_DSN")
	if dsn == "" || os.Getenv("FASTYGO_TEST_ALLOW_TRUNCATE") != "1" {
		b.Skip("set FASTYGO_TEST_POSTGRES_DSN and FASTYGO_TEST_ALLOW_TRUNCATE=1 to run 100k PostgreSQL benchmark")
	}
	ctx := context.Background()
	st, err := postgres.Open(ctx, dsn)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	for _, tbl := range []string{"fastygo_records", "fastygo_datasets"} {
		if _, err := st.DB().Exec(`TRUNCATE TABLE ` + tbl); err != nil {
			b.Fatal(err)
		}
	}
	if err := st.SaveDataset(ctx, domain.Dataset{ID: "crm", Name: "CRM", EntityModel: json.RawMessage(pgBenchSchema)}); err != nil {
		b.Fatal(err)
	}

	// Bulk insert 100k rows via generate_series for fast benchmark setup.
	const seedSQL = `
		INSERT INTO fastygo_records (dataset_id, collection, id, public_id, tenant_key, version, revision, data_json, created_at, updated_at)
		SELECT
			'crm',
			'deals',
			'd' || lpad(i::text, 6, '0'),
			'd' || lpad(i::text, 6, '0'),
			CASE WHEN i % 2 = 0 THEN 't1' ELSE 't2' END,
			1, 1,
			jsonb_build_object(
				'tenant_id', CASE WHEN i % 2 = 0 THEN 't1' ELSE 't2' END,
				'owner_id', 'u' || (i % 20)::text,
				'assignee_id', 'u' || ((i + 3) % 20)::text,
				'group_id', 'g' || (i % 5)::text,
				'stage', (ARRAY['lead','qualified','proposal','won','lost'])[(i % 5) + 1],
				'amount', (i % 1000) + 1
			),
			'2026-01-01T00:00:00Z',
			'2026-01-01T00:00:00Z'
		FROM generate_series(0, 99999) AS s(i)
	`
	if _, err := st.DB().ExecContext(ctx, seedSQL); err != nil {
		b.Fatal(err)
	}

	tCtx := domain.WithTenantScope(ctx, domain.TenantScope{ID: "t1", Field: "tenant_id"})
	pred := domain.FilterOr(
		domain.FilterEq("owner_id", "u1"),
		domain.FilterEq("assignee_id", "u1"),
		domain.FilterEq("group_id", "g0"),
	)
	spec := domain.AggregateSpec{
		Where:   &pred,
		GroupBy: []string{"stage"},
		Metrics: []domain.AggregateMetric{
			{Alias: "cnt", Op: domain.AggCount},
			{Alias: "sum", Op: domain.AggSum, Field: "amount"},
			{Alias: "avg", Op: domain.AggAvg, Field: "amount"},
		},
		OrderBy: []domain.AggregateSort{{Field: "sum", Desc: true}},
	}

	b.Run("Aggregate", func(b *testing.B) {
		runtime.GC()
		var mAfter runtime.MemStats
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := st.Aggregate(tCtx, "crm", "deals", spec)
			if err != nil || len(res.Rows) == 0 {
				b.Fatalf("Aggregate failed: rows=%d err=%v", len(res.Rows), err)
			}
		}
		b.StopTimer()
		runtime.ReadMemStats(&mAfter)
		b.ReportMetric(float64(mAfter.HeapAlloc)/(1024*1024), "heap-MB")
	})

	b.Run("TopN", func(b *testing.B) {
		runtime.GC()
		var mAfter runtime.MemStats
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			page, err := st.ListRecordsQuery(tCtx, "crm", "deals", domain.ListQuery{
				Predicates: []domain.Filter{pred},
				OrderBy:    []domain.SortField{{Field: "amount", Desc: true}},
				Limit:      25,
			})
			if err != nil || len(page.Records) != 25 {
				b.Fatalf("TopN failed: rows=%d err=%v", len(page.Records), err)
			}
		}
		b.StopTimer()
		runtime.ReadMemStats(&mAfter)
		b.ReportMetric(float64(mAfter.HeapAlloc)/(1024*1024), "heap-MB")
	})
}
