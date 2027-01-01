package sqlite_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func BenchmarkSQLiteTrend100k(b *testing.B) {
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "trend100k.db")
	st, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveDataset(ctx, domain.Dataset{ID: "crm", Name: "CRM", EntityModel: json.RawMessage(benchSchema)}); err != nil {
		b.Fatal(err)
	}

	const totalRows = 100000
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO fastygo_records (dataset_id, collection, id, public_id, tenant_key, version, revision, data_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 1, 1, ?, ?, ?)")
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
		id := fmt.Sprintf("d%06d", i)
		payload := fmt.Sprintf(`{"tenant_id":"%s","owner_id":"%s","assignee_id":"%s","group_id":"%s","stage":"lead","amount":%d}`, tenant, owner, assignee, group, (i%1000)+1)
		created := base.Add(time.Duration(i%525600) * time.Minute)
		ts := created.Format(time.RFC3339Nano)
		if _, err := stmt.ExecContext(ctx, "crm", "deals", id, id, tenant, payload, ts, ts); err != nil {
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
	for _, bucket := range []string{domain.BucketDay, domain.BucketMonth} {
		spec := domain.AggregateSpec{
			Where:   &pred,
			Groups:  []domain.AggregateGroup{{Field: "$createdAt", Bucket: bucket, Alias: "bucket"}},
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
			OrderBy: []domain.AggregateSort{{Field: "bucket"}},
		}
		b.Run(bucket, func(b *testing.B) {
			res, err := st.Aggregate(tCtx, "crm", "deals", spec)
			if err != nil || len(res.Rows) == 0 {
				b.Fatalf("Aggregate failed: rows=%d err=%v", len(res.Rows), err)
			}
			b.ReportMetric(float64(len(res.Rows)), "groups")
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := st.Aggregate(tCtx, "crm", "deals", spec); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
