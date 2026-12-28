package sqlstore_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/sqlite"
	"github.com/fastygo/server/pkg/store/sqlstore"
	"github.com/fastygo/server/pkg/store/storetest"
)

func TestSQLStoreDirectContractAndExtras(t *testing.T) {
	ctx := context.Background()

	if _, err := sqlstore.New(ctx, nil, nil); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation on nil db/dialect, got %v", err)
	}

	storetest.RunContractSuite(t, func(t *testing.T) ports.Store {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		sqlstore.ApplyPoolConfig(db, sqlstore.DefaultPoolConfig())
		db.SetMaxOpenConns(1)
		st, err := sqlstore.New(ctx, db, sqlite.Dialect{})
		if err != nil {
			t.Fatalf("sqlstore.New: %v", err)
		}
		if st.Dialect().Name() != "sqlite" || st.DB() == nil {
			t.Fatalf("unexpected dialect or nil DB")
		}
		return st
	})
}

func TestSQLStoreIdempotencyJobsAndUTCTimestampPrecision(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer st.Close()

	if err := st.DeleteDataset(ctx, "missing_ds"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting missing dataset, got %v", err)
	}

	if err := st.SaveDataset(ctx, domain.Dataset{
		ID:                "utc_site",
		Name:              "UTC Site",
		EntityFingerprint: "3:1122334455667788",
	}); err != nil {
		t.Fatalf("SaveDataset: %v", err)
	}

	rec, err := st.CreateRecord(ctx, domain.Record{
		ID:         "r1",
		DatasetID:  "utc_site",
		Collection: "events",
		Data:       map[string]any{"title": "Precision"},
	})
	if err != nil {
		t.Fatalf("CreateRecord: %v", err)
	}
	loaded, err := st.GetRecord(ctx, "utc_site", "events", "r1")
	if err != nil {
		t.Fatalf("GetRecord: %v", err)
	}
	if loaded.CreatedAt.Location() != time.UTC || !loaded.CreatedAt.Equal(rec.CreatedAt) {
		t.Fatalf("UTC timestamp precision mismatch: created=%v loaded=%v", rec.CreatedAt, loaded.CreatedAt)
	}

	if err := st.ImportIdempotency(ctx, "utc_site", map[string]string{"k1": "r1", "k2": "r2"}); err != nil {
		t.Fatalf("ImportIdempotency: %v", err)
	}
	exp, err := st.ExportIdempotency(ctx, "utc_site")
	if err != nil || len(exp) != 2 || exp["k1"] != "r1" {
		t.Fatalf("ExportIdempotency mismatch: %+v err=%v", exp, err)
	}

	if err := st.Enqueue(ctx, domain.Job{ID: "j1", DatasetID: "utc_site", Topic: "t.one", Payload: json.RawMessage(`{"x":1}`)}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	jobs, err := st.ListJobs(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].ID != "j1" {
		t.Fatalf("ListJobs mismatch: %+v err=%v", jobs, err)
	}
}

func TestSQLStoreValidationAndNotFoundBranches(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer st.Close()

	if _, err := st.ListRecords(ctx, "no_ds", "posts"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound ListRecords, got %v", err)
	}
	if _, err := st.ExportSnapshot(ctx, "no_ds", 0); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound ExportSnapshot, got %v", err)
	}
	if _, err := st.CreateRecord(ctx, domain.Record{ID: "", DatasetID: "no_ds", Collection: "posts"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation CreateRecord, got %v", err)
	}
	if _, err := st.CreateRecord(ctx, domain.Record{ID: "r1", DatasetID: "no_ds", Collection: "posts"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound CreateRecord missing dataset, got %v", err)
	}
	if _, err := st.UpdateRecord(ctx, domain.Record{ID: "", DatasetID: "no_ds", Collection: "posts"}, 1); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation UpdateRecord, got %v", err)
	}
	if _, err := st.UpdateRecord(ctx, domain.Record{ID: "r1", DatasetID: "no_ds", Collection: "posts", Version: 1}, 1); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound UpdateRecord missing record, got %v", err)
	}
	if err := st.ApplySnapshot(ctx, domain.Snapshot{}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation ApplySnapshot, got %v", err)
	}
	if err := st.ApplySnapshot(ctx, domain.Snapshot{
		SchemaVersion:     domain.SnapshotSchemaVersion,
		DatasetID:         "no_ds",
		EntityFingerprint: "3:1234567890abcdef",
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound ApplySnapshot missing dataset, got %v", err)
	}
	if err := st.Enqueue(ctx, domain.Job{ID: "j_bad", Topic: ""}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation Enqueue, got %v", err)
	}
	sqlstore.ApplyPoolConfig(nil, sqlstore.DefaultPoolConfig())
}
