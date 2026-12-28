package storetest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

// Factory creates a fresh isolated Store instance for each contract subtest.
type Factory func(t *testing.T) ports.Store

// RunContractSuite verifies that any ports.Store driver satisfies the exact fastygo/server contract.
func RunContractSuite(t *testing.T, newStore Factory) {
	t.Helper()

	t.Run("DatasetLifecycle", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()

		if err := st.SaveDataset(ctx, domain.Dataset{ID: "BAD ID", Name: "x"}); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected ErrValidation for invalid dataset id, got %v", err)
		}

		ds := domain.Dataset{
			ID:                "site_alpha",
			Name:              "Alpha Site",
			EntityModel:       json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"alpha","collections":[]}`),
			EntityFingerprint: "3:abcdef0123456789",
		}
		if err := st.SaveDataset(ctx, ds); err != nil {
			t.Fatalf("SaveDataset: %v", err)
		}
		got, err := st.GetDataset(ctx, "site_alpha")
		if err != nil {
			t.Fatalf("GetDataset: %v", err)
		}
		if got.Name != "Alpha Site" || got.EntityFingerprint != ds.EntityFingerprint {
			t.Fatalf("unexpected dataset: %+v", got)
		}

		ds.Name = "Alpha Site v2"
		if err := st.SaveDataset(ctx, ds); err != nil {
			t.Fatalf("SaveDataset update: %v", err)
		}
		got2, err := st.GetDataset(ctx, "site_alpha")
		if err != nil || got2.Name != "Alpha Site v2" {
			t.Fatalf("expected updated name, got %+v err=%v", got2, err)
		}

		list, err := st.ListDatasets(ctx)
		if err != nil || len(list) != 1 {
			t.Fatalf("ListDatasets: len=%d err=%v", len(list), err)
		}

		if err := st.DeleteDataset(ctx, "site_alpha"); err != nil {
			t.Fatalf("DeleteDataset: %v", err)
		}
		if _, err := st.GetDataset(ctx, "site_alpha"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound after delete, got %v", err)
		}
	})

	t.Run("RecordsConcurrencyTombstonesAndIdempotency", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()

		if err := st.SaveDataset(ctx, domain.Dataset{
			ID:                "crm_main",
			Name:              "CRM Main",
			EntityFingerprint: "3:1111222233334444",
		}); err != nil {
			t.Fatalf("SaveDataset: %v", err)
		}

		r1, err := st.CreateRecord(ctx, domain.Record{
			ID:         "deal_1",
			DatasetID:  "crm_main",
			Collection: "deals",
			Data:       map[string]any{"title": "ACME", "amount": float64(1500)},
		})
		if err != nil {
			t.Fatalf("CreateRecord: %v", err)
		}
		if r1.Version != 1 || r1.Revision != 1 {
			t.Fatalf("expected version=1 revision=1, got v=%d rev=%d", r1.Version, r1.Revision)
		}

		if _, err := st.CreateRecord(ctx, domain.Record{
			ID:         "deal_1",
			DatasetID:  "crm_main",
			Collection: "deals",
			Data:       map[string]any{"title": "Duplicate"},
		}); !errors.Is(err, domain.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate, got %v", err)
		}

		r1.Data["title"] = "ACME Updated"
		r2, err := st.UpdateRecord(ctx, r1, 1)
		if err != nil {
			t.Fatalf("UpdateRecord: %v", err)
		}
		if r2.Version != 2 || r2.Revision != 2 {
			t.Fatalf("expected version=2 revision=2, got v=%d rev=%d", r2.Version, r2.Revision)
		}

		if _, err := st.UpdateRecord(ctx, r2, 1); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("expected ErrVersionConflict, got %v", err)
		}

		rows, err := st.ListRecords(ctx, "crm_main", "deals")
		if err != nil || len(rows) != 1 || rows[0].Data["title"] != "ACME Updated" {
			t.Fatalf("ListRecords mismatch: %+v err=%v", rows, err)
		}

		tb, err := st.DeleteRecord(ctx, "crm_main", "deals", "deal_1")
		if err != nil {
			t.Fatalf("DeleteRecord: %v", err)
		}
		if tb.ID != "deal_1" || tb.Collection != "deals" || tb.Revision != 3 {
			t.Fatalf("unexpected tombstone: %+v", tb)
		}
		if _, err := st.DeleteRecord(ctx, "crm_main", "deals", "missing_id"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound deleting missing record, got %v", err)
		}
		if _, err := st.GetRecord(ctx, "crm_main", "deals", "deal_1"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound after delete, got %v", err)
		}

		id1, exists1, err := st.RecordIdempotency(ctx, "crm_main", "form:k1", "rec_a")
		if err != nil || exists1 || id1 != "rec_a" {
			t.Fatalf("first idempotency failed: id=%s exists=%v err=%v", id1, exists1, err)
		}
		id2, exists2, err := st.RecordIdempotency(ctx, "crm_main", "form:k1", "rec_b")
		if err != nil || !exists2 || id2 != "rec_a" {
			t.Fatalf("second idempotency failed: id=%s exists=%v err=%v", id2, exists2, err)
		}
	})

	t.Run("SnapshotDeltaAndAtomicApply", func(t *testing.T) {
		ctx := context.Background()
		src := newStore(t)
		defer src.Close()
		dst := newStore(t)
		defer dst.Close()

		ds := domain.Dataset{
			ID:                "blog_ru",
			Name:              "Blog RU",
			EntityFingerprint: "3:aaaa1111bbbb2222",
		}
		if err := src.SaveDataset(ctx, ds); err != nil {
			t.Fatalf("src SaveDataset: %v", err)
		}
		if err := dst.SaveDataset(ctx, ds); err != nil {
			t.Fatalf("dst SaveDataset: %v", err)
		}

		if _, err := src.CreateRecord(ctx, domain.Record{
			ID: "p1", DatasetID: "blog_ru", Collection: "posts", Data: map[string]any{"slug": "one"},
		}); err != nil {
			t.Fatalf("create p1: %v", err)
		}
		if _, err := src.CreateRecord(ctx, domain.Record{
			ID: "p2", DatasetID: "blog_ru", Collection: "posts", Data: map[string]any{"slug": "two"},
		}); err != nil {
			t.Fatalf("create p2: %v", err)
		}

		fullSnap, err := src.ExportSnapshot(ctx, "blog_ru", 0)
		if err != nil {
			t.Fatalf("ExportSnapshot full: %v", err)
		}
		if len(fullSnap.Collections["posts"]) != 2 {
			t.Fatalf("expected 2 posts in full snapshot, got %d", len(fullSnap.Collections["posts"]))
		}
		if err := dst.ApplySnapshot(ctx, fullSnap); err != nil {
			t.Fatalf("dst ApplySnapshot full: %v", err)
		}

		since := fullSnap.Revision
		if _, err := src.DeleteRecord(ctx, "blog_ru", "posts", "p1"); err != nil {
			t.Fatalf("delete p1: %v", err)
		}
		deltaSnap, err := src.ExportSnapshot(ctx, "blog_ru", since)
		if err != nil {
			t.Fatalf("ExportSnapshot delta: %v", err)
		}
		if len(deltaSnap.Tombstones) != 1 || deltaSnap.Tombstones[0].ID != "p1" {
			t.Fatalf("expected 1 tombstone for p1, got %+v", deltaSnap.Tombstones)
		}
		if err := dst.ApplySnapshot(ctx, deltaSnap); err != nil {
			t.Fatalf("dst ApplySnapshot delta: %v", err)
		}

		remaining, err := dst.ListRecords(ctx, "blog_ru", "posts")
		if err != nil || len(remaining) != 1 || remaining[0].ID != "p2" {
			t.Fatalf("expected only p2 remaining after tombstone sync, got %+v err=%v", remaining, err)
		}

		badSnap := fullSnap
		badSnap.EntityFingerprint = "3:ffffffffffffffff"
		if err := dst.ApplySnapshot(ctx, badSnap); !errors.Is(err, domain.ErrFingerprintMismatch) {
			t.Fatalf("expected ErrFingerprintMismatch, got %v", err)
		}
	})

	t.Run("MediaBlobsAndJobQueue", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()

		payload := []byte("hello content-addressed media")
		d1, err := st.PutBlob(ctx, payload)
		if err != nil {
			t.Fatalf("PutBlob: %v", err)
		}
		d2, err := st.PutBlob(ctx, payload)
		if err != nil || d1 != d2 {
			t.Fatalf("expected deterministic sha256 digest, got %s vs %s err=%v", d1, d2, err)
		}
		got, err := st.GetBlob(ctx, d1)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("GetBlob mismatch: %v", err)
		}
		digests, err := st.ListBlobs(ctx)
		if err != nil || len(digests) != 1 || digests[0] != d1 {
			t.Fatalf("ListBlobs mismatch: %v err=%v", digests, err)
		}
		if _, err := st.GetBlob(ctx, "sha256:missing"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for missing blob, got %v", err)
		}

		if err := st.Enqueue(ctx, domain.Job{ID: "j1", DatasetID: "site_a", Topic: "cms.publish", Payload: json.RawMessage(`{"id":"1"}`)}); err != nil {
			t.Fatalf("Enqueue j1: %v", err)
		}
		if err := st.Enqueue(ctx, domain.Job{ID: "j2", DatasetID: "site_a", Topic: "crm.stale", Payload: json.RawMessage(`{"id":"2"}`)}); err != nil {
			t.Fatalf("Enqueue j2: %v", err)
		}
		if st.Len() != 2 {
			t.Fatalf("expected queue len 2, got %d", st.Len())
		}
		j1, ok, err := st.Dequeue(ctx)
		if err != nil || !ok || j1.ID != "j1" {
			t.Fatalf("expected FIFO j1, got %+v ok=%v err=%v", j1, ok, err)
		}
		j2, ok, err := st.Dequeue(ctx)
		if err != nil || !ok || j2.ID != "j2" {
			t.Fatalf("expected FIFO j2, got %+v ok=%v err=%v", j2, ok, err)
		}
		_, ok, err = st.Dequeue(ctx)
		if err != nil || ok {
			t.Fatalf("expected empty queue, got ok=%v err=%v", ok, err)
		}
	})
}
