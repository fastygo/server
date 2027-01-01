package sqlite_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/sqlite"
)

const benchSchema = `{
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

func BenchmarkSQLiteAggregate100k(b *testing.B) {
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "bench100k.db")
	st, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveDataset(ctx, domain.Dataset{ID: "crm", Name: "CRM", EntityModel: json.RawMessage(benchSchema)}); err != nil {
		b.Fatal(err)
	}

	const totalRows = 100000
	stages := []string{"lead", "qualified", "proposal", "won", "lost"}
	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO fastygo_records (dataset_id, collection, id, public_id, tenant_key, version, revision, data_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 1, 1, ?, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")`)
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < totalRows; i++ {
		tenant := "t1"
		if i%2 == 1 {
			tenant = "t2"
		}
		owner := fmt.Sprintf("u%d", i%20)
		assignee := fmt.Sprintf("u%d", (i+3)%20)
		group := fmt.Sprintf("g%d", i%5)
		stage := stages[i%len(stages)]
		amount := (i % 1000) + 1
		id := fmt.Sprintf("d%06d", i)
		payload := fmt.Sprintf(`{"tenant_id":"%s","owner_id":"%s","assignee_id":"%s","group_id":"%s","stage":"%s","amount":%d}`, tenant, owner, assignee, group, stage, amount)
		if _, err := stmt.ExecContext(ctx, "crm", "deals", id, id, tenant, payload); err != nil {
			b.Fatal(err)
		}
	}
	if err := stmt.Close(); err != nil {
		b.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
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
		var mBefore, mAfter runtime.MemStats
		runtime.ReadMemStats(&mBefore)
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
		var mBefore, mAfter runtime.MemStats
		runtime.ReadMemStats(&mBefore)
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
