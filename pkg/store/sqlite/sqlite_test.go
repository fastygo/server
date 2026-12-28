package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/sqlite"
	"github.com/fastygo/server/pkg/store/storetest"
)

func TestSQLiteInMemoryContractSuite(t *testing.T) {
	storetest.RunContractSuite(t, func(t *testing.T) ports.Store {
		st, err := sqlite.Open(context.Background(), ":memory:")
		if err != nil {
			t.Fatalf("sqlite.Open(:memory:): %v", err)
		}
		return st
	})
}

func TestSQLiteFilePersistenceAcrossReopen(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "fastygo.db")

	st1, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open 1: %v", err)
	}
	if err := st1.SaveDataset(ctx, domain.Dataset{
		ID:                "persisted_site",
		Name:              "Persisted",
		EntityFingerprint: "3:1234567890abcdef",
	}); err != nil {
		t.Fatalf("SaveDataset: %v", err)
	}
	if _, err := st1.CreateRecord(ctx, domain.Record{
		ID: "r1", DatasetID: "persisted_site", Collection: "items", Data: map[string]any{"name": "Disk"},
	}); err != nil {
		t.Fatalf("CreateRecord: %v", err)
	}
	if err := st1.Close(); err != nil {
		t.Fatalf("close 1: %v", err)
	}

	st2, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open 2: %v", err)
	}
	defer st2.Close()

	rec, err := st2.GetRecord(ctx, "persisted_site", "items", "r1")
	if err != nil || rec.Data["name"] != "Disk" {
		t.Fatalf("expected persisted record after reopen, got %+v err=%v", rec, err)
	}
}

func TestSQLiteEmptyDSNDefaultsToMemoryAndUniqueHelper(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, "")
	if err != nil {
		t.Fatalf("sqlite.Open empty: %v", err)
	}
	_ = st.Close()
	d := sqlite.Dialect{}
	if d.DriverName() != "sqlite" || d.Bind(1) != "?" || d.IsUniqueViolation(nil) {
		t.Fatalf("unexpected sqlite dialect helper values")
	}
}
