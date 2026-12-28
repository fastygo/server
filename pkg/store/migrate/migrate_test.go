package migrate_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/migrate"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestCrossDriverMigrationMemoryToSQLiteAndBack(t *testing.T) {
	ctx := context.Background()
	memSrc := memory.NewStore()
	defer memSrc.Close()

	sqlDst, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "migrated.db"))
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer sqlDst.Close()

	if err := memSrc.SaveDataset(ctx, domain.Dataset{
		ID:                "store_eu",
		Name:              "Store EU",
		EntityModel:       json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"store","collections":[]}`),
		EntityFingerprint: "3:9999888877776666",
	}); err != nil {
		t.Fatalf("SaveDataset: %v", err)
	}
	if _, err := memSrc.CreateRecord(ctx, domain.Record{
		ID: "p1", DatasetID: "store_eu", Collection: "products", Data: map[string]any{"title": "Chair"},
	}); err != nil {
		t.Fatalf("create p1: %v", err)
	}
	if _, err := memSrc.CreateRecord(ctx, domain.Record{
		ID: "p2", DatasetID: "store_eu", Collection: "products", Data: map[string]any{"title": "Lamp"},
	}); err != nil {
		t.Fatalf("create p2: %v", err)
	}
	if _, err := memSrc.DeleteRecord(ctx, "store_eu", "products", "p2"); err != nil {
		t.Fatalf("delete p2: %v", err)
	}

	rep, err := migrate.CopyAll(ctx, memSrc, sqlDst)
	if err != nil {
		t.Fatalf("CopyAll memory->sqlite: %v", err)
	}
	if rep.Datasets != 1 || rep.Records != 1 || rep.Tombstones != 1 {
		t.Fatalf("unexpected migration report: %+v", rep)
	}

	memBack := memory.NewStore()
	defer memBack.Close()
	rep2, err := migrate.CopyAll(ctx, sqlDst, memBack)
	if err != nil {
		t.Fatalf("CopyAll sqlite->memory: %v", err)
	}
	if rep2.Datasets != 1 || rep2.Records != 1 || rep2.Tombstones != 1 {
		t.Fatalf("unexpected return migration report: %+v", rep2)
	}
	rec, err := memBack.GetRecord(ctx, "store_eu", "products", "p1")
	if err != nil || rec.Data["title"] != "Chair" {
		t.Fatalf("expected Chair after roundtrip migration, got %+v err=%v", rec, err)
	}
}
