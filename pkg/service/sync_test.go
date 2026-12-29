package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func eachStore(t *testing.T, fn func(t *testing.T, st ports.Store, svc *service.CoreService)) {
	t.Helper()
	for _, name := range []string{"memory", "sqlite"} {
		t.Run(name, func(t *testing.T) {
			var st ports.Store = memory.NewStore()
			if name == "sqlite" {
				s, err := sqlite.Open(context.Background(), ":memory:")
				if err != nil {
					t.Fatal(err)
				}
				st = s
			}
			t.Cleanup(func() { st.Close() })
			fn(t, st, service.NewCoreService(st, st, st, st, st))
		})
	}
}

func TestApplySnapshotValidatesRecordsAgainstSchema(t *testing.T) {
	ctx := context.Background()
	p := domain.OfflinePrincipal{}
	eachStore(t, func(t *testing.T, st ports.Store, svc *service.CoreService) {
		ds, err := svc.CreateDataset(ctx, p, domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(auditSchema)})
		if err != nil {
			t.Fatal(err)
		}
		rec := func(col, id string, data map[string]any) domain.Record {
			return domain.Record{ID: id, DatasetID: "app", Collection: col, Version: 1, Revision: 1, Data: data}
		}
		good := rec("leads", "ok", map[string]any{"title": "fine"})
		snap := domain.Snapshot{SchemaVersion: domain.SnapshotSchemaVersion, DatasetID: "app", EntityFingerprint: ds.EntityFingerprint, Revision: 1,
			Collections: map[string][]domain.Record{"leads": {good, rec("leads", "bad", map[string]any{"title": 42})}}}
		if err := svc.ApplySnapshot(ctx, p, snap); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected ErrValidation, got %v", err)
		}
		snap.Collections = map[string][]domain.Record{"leads": {good}, "ghosts": {rec("ghosts", "g", map[string]any{})}}
		if err := svc.ApplySnapshot(ctx, p, snap); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected ErrValidation for unknown collection, got %v", err)
		}
		if _, err := st.GetRecord(ctx, "app", "leads", "ok"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("invalid import was partially applied: %v", err)
		}
		snap.Collections = map[string][]domain.Record{"leads": {good}}
		if err := svc.ApplySnapshot(ctx, p, snap); err != nil {
			t.Fatal(err)
		}
		snap.Collections = map[string][]domain.Record{"leads": {rec("leads", "ok", map[string]any{"title": "other"})}}
		if err := svc.ApplySnapshot(ctx, p, snap); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("expected conflict, got %v", err)
		}
		if list, err := svc.SyncConflicts(ctx, p, "app"); err != nil || len(list) != 1 {
			t.Fatalf("conflict not recorded: %+v %v", list, err)
		}
	})
}

func TestSyncModeSelection(t *testing.T) {
	ctx := context.Background()
	p := domain.OfflinePrincipal{}
	eachStore(t, func(t *testing.T, st ports.Store, svc *service.CoreService) {
		ds, err := svc.CreateDataset(ctx, p, domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(auditSchema)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.CreateRecord(ctx, p, "app", "leads", "r1", map[string]any{"title": "one"}); err != nil {
			t.Fatal(err)
		}
		snap := domain.Snapshot{SchemaVersion: domain.SnapshotSchemaVersion, DatasetID: "app", EntityFingerprint: ds.EntityFingerprint, Revision: 9,
			Collections: map[string][]domain.Record{"leads": {{ID: "r1", DatasetID: "app", Collection: "leads", Version: 2, Revision: 9, Data: map[string]any{"title": "two"}}}}}
		if err := svc.SetSyncMode("other"); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("unknown mode: %v", err)
		}
		if err := svc.ApplySnapshot(ctx, p, snap); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("causal mode accepted unknown ancestry: %v", err)
		}
		if err := svc.SetSyncMode(domain.SyncMirror); err != nil {
			t.Fatal(err)
		}
		if err := svc.ApplySnapshot(ctx, p, snap); err != nil {
			t.Fatalf("mirror mode: %v", err)
		}
	})
}
