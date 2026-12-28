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

func TestCrossDriverMigrationFullWithMediaIdempotencyJobsAndVerify(t *testing.T) {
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
	if _, _, err := memSrc.RecordIdempotency(ctx, "store_eu", "web:req-1", "p1"); err != nil {
		t.Fatalf("RecordIdempotency: %v", err)
	}
	if _, err := memSrc.PutBlob(ctx, []byte("chair-photo-bytes")); err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if err := memSrc.Enqueue(ctx, domain.Job{ID: "j1", DatasetID: "store_eu", Topic: "cms.publish", Payload: json.RawMessage(`{"id":"p1"}`)}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	opts := migrate.Options{IncludeMedia: true, IncludeIdempotency: true, IncludeJobs: true}
	rep, err := migrate.CopyAllWithOptions(ctx, memSrc, sqlDst, opts)
	if err != nil {
		t.Fatalf("CopyAllWithOptions memory->sqlite: %v", err)
	}
	if rep.Datasets != 1 || rep.Records != 1 || rep.Tombstones != 1 || rep.Blobs != 1 || rep.IdempotencyKeys != 1 || rep.Jobs != 1 {
		t.Fatalf("unexpected migration report: %+v", rep)
	}

	vrep, err := migrate.Verify(ctx, memSrc, sqlDst, opts)
	if err != nil {
		t.Fatalf("Verify memory->sqlite failed: %v", err)
	}
	if vrep.Datasets != 1 || vrep.Records != 1 || vrep.Tombstones != 1 || vrep.Blobs != 1 || vrep.IdempotencyKeys != 1 || vrep.Jobs != 1 {
		t.Fatalf("unexpected verify report: %+v", vrep)
	}

	// Roundtrip sqlite -> memory via default CopyAll.
	memBack := memory.NewStore()
	defer memBack.Close()
	rep2, err := migrate.CopyAll(ctx, sqlDst, memBack)
	if err != nil || rep2.Blobs != 1 || rep2.Records != 1 {
		t.Fatalf("CopyAll sqlite->memory: %+v err=%v", rep2, err)
	}
	if _, err := migrate.Verify(ctx, sqlDst, memBack, migrate.DefaultOptions()); err != nil {
		t.Fatalf("Verify sqlite->memory: %v", err)
	}

	// Tamper with destination and ensure Verify fails closed.
	if _, err := memBack.CreateRecord(ctx, domain.Record{
		ID: "p_extra", DatasetID: "store_eu", Collection: "products", Data: map[string]any{"title": "Drift"},
	}); err != nil {
		t.Fatalf("tamper create: %v", err)
	}
	if _, err := migrate.Verify(ctx, sqlDst, memBack, migrate.DefaultOptions()); err == nil {
		t.Fatalf("expected Verify to fail on drifted destination")
	}
}

func TestVerifyDetectsAllDriftClasses(t *testing.T) {
	ctx := context.Background()
	src := memory.NewStore()
	dst := memory.NewStore()
	defer src.Close()
	defer dst.Close()

	_ = src.SaveDataset(ctx, domain.Dataset{ID: "d1", Name: "D1", EntityFingerprint: "3:1111111111111111"})
	// Dataset count mismatch
	if _, err := migrate.Verify(ctx, src, dst, migrate.DefaultOptions()); err == nil {
		t.Fatalf("expected dataset count mismatch error")
	}
	// Fingerprint mismatch
	_ = dst.SaveDataset(ctx, domain.Dataset{ID: "d1", Name: "D1", EntityFingerprint: "3:2222222222222222"})
	if _, err := migrate.Verify(ctx, src, dst, migrate.DefaultOptions()); err == nil {
		t.Fatalf("expected fingerprint mismatch error")
	}
	// Fix fingerprint, mismatch blob count
	_ = dst.SaveDataset(ctx, domain.Dataset{ID: "d1", Name: "D1", EntityFingerprint: "3:1111111111111111"})
	_, _ = src.PutBlob(ctx, []byte("b1"))
	if _, err := migrate.Verify(ctx, src, dst, migrate.DefaultOptions()); err == nil {
		t.Fatalf("expected blob count mismatch error")
	}
	_, _ = dst.PutBlob(ctx, []byte("b2"))
	if _, err := migrate.Verify(ctx, src, dst, migrate.DefaultOptions()); err == nil {
		t.Fatalf("expected blob digest mismatch error")
	}
	// Job queue length mismatch
	_ = src.Enqueue(ctx, domain.Job{ID: "j1", DatasetID: "d1", Topic: "t"})
	if _, err := migrate.Verify(ctx, src, dst, migrate.Options{IncludeJobs: true}); err == nil {
		t.Fatalf("expected job queue length mismatch error")
	}
	// Idempotency mismatch
	_, _, _ = src.RecordIdempotency(ctx, "d1", "k1", "r1")
	if _, err := migrate.Verify(ctx, src, dst, migrate.Options{IncludeIdempotency: true}); err == nil {
		t.Fatalf("expected idempotency count mismatch error")
	}
	_, _, _ = dst.RecordIdempotency(ctx, "d1", "k1", "r_other")
	if _, err := migrate.Verify(ctx, src, dst, migrate.Options{IncludeIdempotency: true}); err == nil {
		t.Fatalf("expected idempotency value mismatch error")
	}
}
