package migrate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/migrate"
	"github.com/fastygo/server/pkg/store/sqlite"
)

type noConflicts struct{ ports.Store }

func TestMigrationCopiesAndVerifiesConflicts(t *testing.T) {
	ctx := context.Background()
	src, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if err := src.SaveDataset(ctx, domain.Dataset{ID: "site", Name: "Site", EntityFingerprint: "3:abcdef123456"}); err != nil {
		t.Fatal(err)
	}
	r, err := src.CreateRecord(ctx, domain.Record{ID: "r1", DatasetID: "site", Collection: "notes", Data: map[string]any{"v": "one"}})
	if err != nil {
		t.Fatal(err)
	}
	r.Data["v"] = "local"
	if _, err := src.UpdateRecord(ctx, r, r.Version); err != nil {
		t.Fatal(err)
	}
	snap, _ := src.ExportSnapshot(ctx, "site", 0)
	snap.Collections["notes"][0].Data = map[string]any{"v": "remote"}
	if err := src.ApplySnapshot(ctx, snap); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("expected conflict: %v", err)
	}

	opts := migrate.Options{IncludeMedia: true, IncludeJobs: true, IncludeIdempotency: true}
	rep, err := migrate.CopyAllWithOptions(ctx, src, dst, opts)
	if err != nil || rep.Conflicts != 1 {
		t.Fatalf("copy: %+v %v", rep, err)
	}
	list, _ := dst.ListSyncConflicts(ctx, "site")
	if len(list) != 1 || list[0].Local.Data["v"] != "local" || list[0].Remote.Data["v"] != "remote" {
		t.Fatalf("conflict not copied: %+v", list)
	}
	if v, err := migrate.Verify(ctx, src, dst, opts); err != nil || v.Conflicts != 1 {
		t.Fatalf("verify: %+v %v", v, err)
	}

	changed := list[0]
	changed.Remote.Data = map[string]any{"v": "tampered"}
	if err := dst.RecordSyncConflicts(ctx, []domain.SyncConflict{changed}); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Verify(ctx, src, dst, opts); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("changed conflict not detected: %v", err)
	}

	plain := noConflicts{memory.NewStore()}
	if _, err := migrate.CopyAll(ctx, src, plain); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("target without ConflictStore accepted: %v", err)
	}
	if _, err := plain.GetDataset(ctx, "site"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("refused migration wrote the dataset: %v", err)
	}
	if _, err := migrate.Verify(ctx, src, noConflicts{dst}, opts); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("verify without ConflictStore: %v", err)
	}
}
