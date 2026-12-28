package memory_test

import (
	"context"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestStoreCRUDConcurrencyTombstonesAndSnapshot(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()

	ds := domain.Dataset{
		ID:                "site_a",
		Name:              "Site A",
		EntityFingerprint: "3:1111222233334444",
	}
	if err := st.SaveDataset(ctx, ds); err != nil {
		t.Fatalf("save dataset: %v", err)
	}

	created, err := st.CreateRecord(ctx, domain.Record{
		ID:         "r1",
		DatasetID:  "site_a",
		Collection: "entries",
		Data:       map[string]any{"title": "v1"},
	})
	if err != nil || created.Version != 1 || created.Revision != 1 {
		t.Fatalf("unexpected create result: %+v err=%v", created, err)
	}

	// Optimistic concurrency conflict check
	if _, err := st.UpdateRecord(ctx, created, 99); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}

	created.Data["title"] = "v2"
	updated, err := st.UpdateRecord(ctx, created, 1)
	if err != nil || updated.Version != 2 {
		t.Fatalf("expected version 2, got %+v err=%v", updated, err)
	}

	tb, err := st.DeleteRecord(ctx, "site_a", "entries", "r1")
	if err != nil || tb.Revision != 3 {
		t.Fatalf("expected tombstone at revision 3, got %+v err=%v", tb, err)
	}

	// Export delta since revision 2 should carry tombstone
	delta, err := st.ExportSnapshot(ctx, "site_a", 2)
	if err != nil || len(delta.Tombstones) != 1 || delta.Tombstones[0].ID != "r1" {
		t.Fatalf("expected 1 tombstone in delta, got %+v err=%v", delta, err)
	}

	// Mirror target applies delta and deletes its copy of r1
	mirror := memory.NewStore()
	_ = mirror.SaveDataset(ctx, ds)
	_, _ = mirror.CreateRecord(ctx, domain.Record{
		ID:         "r1",
		DatasetID:  "site_a",
		Collection: "entries",
		Data:       map[string]any{"title": "v1"},
	})
	if err := mirror.ApplySnapshot(ctx, delta); err != nil {
		t.Fatalf("apply delta snapshot: %v", err)
	}
	if _, err := mirror.GetRecord(ctx, "site_a", "entries", "r1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected r1 deleted on mirror via tombstone, got %v", err)
	}
}
