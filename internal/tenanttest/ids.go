package tenanttest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

// RunTenantIDs checks that record IDs are unique per tenant.
func RunTenantIDs(t *testing.T, open func(*testing.T) ports.Store) {
	ctx := context.Background()
	st := open(t)
	t.Cleanup(func() { st.Close() })
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const ds = "tids"
	_, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: ds, Name: ds, EntityModel: json.RawMessage(syncTenantModel)})
	must(err)
	t.Cleanup(func() { _ = st.DeleteDataset(context.Background(), ds) })
	must(svc.EnsureIndex(ctx, admin, ds, domain.IndexSpec{Name: "by_title", Collection: "deals", Fields: []string{"title"}}))
	caps := []domain.Capability{domain.CapRecordsRead, domain.CapRecordsWrite, domain.CapSnapshotRead, domain.CapSnapshotWrite, domain.CapPIIRead}
	pa := domain.WithTenant(domain.NewTokenPrincipal("a", caps...), "a")
	pb := domain.WithTenant(domain.NewTokenPrincipal("b", caps...), "b")

	_, err = svc.CreateRecord(ctx, pa, ds, "deals", "shared", map[string]any{"title": "from-a"})
	must(err)
	_, err = svc.CreateRecord(ctx, pb, ds, "deals", "shared", map[string]any{"title": "from-b"})
	must(err)
	if _, err := svc.CreateRecord(ctx, pb, ds, "deals", "shared", map[string]any{"title": "again"}); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("same tenant duplicate: %v", err)
	}
	ra, err := svc.GetRecord(ctx, pa, ds, "deals", "shared")
	must(err)
	rb, err := svc.GetRecord(ctx, pb, ds, "deals", "shared")
	must(err)
	if ra.Data["title"] != "from-a" || rb.Data["title"] != "from-b" {
		t.Fatalf("cross-tenant read: a=%v b=%v", ra.Data, rb.Data)
	}

	// Update and delete touch only the caller's row.
	_, err = svc.PatchRecord(ctx, pb, ds, "deals", "shared", map[string]any{"title": "b-patched"}, rb.Version)
	must(err)
	ra, err = svc.GetRecord(ctx, pa, ds, "deals", "shared")
	must(err)
	if ra.Data["title"] != "from-a" {
		t.Fatalf("tenant b patch changed tenant a: %v", ra.Data)
	}
	rows, err := svc.LookupIndex(ctx, pa, ds, "deals", "by_title", "b-patched")
	must(err)
	if len(rows) != 0 {
		t.Fatalf("tenant a index lookup sees tenant b: %+v", rows)
	}
	rows, err = svc.LookupIndex(ctx, pb, ds, "deals", "by_title", "b-patched")
	must(err)
	if len(rows) != 1 || rows[0].ID != "shared" {
		t.Fatalf("tenant b index lookup: %+v", rows)
	}

	snap, err := svc.ExportSnapshot(ctx, pb, ds, 0)
	must(err)
	if list := snap.Collections["deals"]; len(list) != 1 || list[0].Data["title"] != "b-patched" || list[0].ID != "shared" {
		t.Fatalf("tenant b export: %+v", list)
	}

	_, err = svc.DeleteRecord(ctx, pb, ds, "deals", "shared")
	must(err)
	if _, err := svc.GetRecord(ctx, pb, ds, "deals", "shared"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("tenant b delete: %v", err)
	}
	ra, err = svc.GetRecord(ctx, pa, ds, "deals", "shared")
	must(err)
	if ra.Data["title"] != "from-a" {
		t.Fatalf("tenant b delete changed tenant a: %v", ra.Data)
	}
	snap, err = svc.ExportSnapshot(ctx, pa, ds, 0)
	must(err)
	if len(snap.Tombstones) != 0 {
		t.Fatalf("tenant a sees tenant b tombstone: %+v", snap.Tombstones)
	}
	snap, err = svc.ExportSnapshot(ctx, pb, ds, 0)
	must(err)
	if len(snap.Tombstones) != 1 || snap.Tombstones[0].ID != "shared" {
		t.Fatalf("tenant b tombstone: %+v", snap.Tombstones)
	}
	// Recreate in tenant b continues its own version sequence.
	rec, err := svc.CreateRecord(ctx, pb, ds, "deals", "shared", map[string]any{"title": "b-again"})
	must(err)
	if rec.Version != 3 {
		t.Fatalf("recreated version: %d", rec.Version)
	}

	// A tenant snapshot import of a shared ID touches only that tenant's row.
	full, err := svc.ExportSnapshot(ctx, admin, ds, 0)
	must(err)
	imp := full
	now := rec.UpdatedAt
	imp.Collections = map[string][]domain.Record{"deals": {{ID: "shared", DatasetID: ds, Collection: "deals", Version: 1, Data: map[string]any{"title": "b-imported", "tenant_id": "b"}, CreatedAt: now, UpdatedAt: now}}}
	imp.Tombstones = nil
	if err := svc.ApplySnapshot(ctx, pb, imp); err != nil {
		t.Logf("tenant b import of shared id: %v", err)
	}
	ra, err = svc.GetRecord(ctx, pa, ds, "deals", "shared")
	must(err)
	if ra.Data["title"] != "from-a" {
		t.Fatalf("tenant b import changed tenant a record: %v", ra.Data)
	}
	imp.Collections = map[string][]domain.Record{}
	imp.Tombstones = []domain.Tombstone{{Collection: "deals", ID: "shared", Revision: 99, Version: 99, DeletedAt: now}}
	if err := svc.ApplySnapshot(ctx, pb, imp); err != nil {
		t.Logf("tenant b tombstone of shared id: %v", err)
	}
	ra, err = svc.GetRecord(ctx, pa, ds, "deals", "shared")
	if err != nil || ra.Data["title"] != "from-a" {
		t.Fatalf("tenant b tombstone import changed tenant a record: %v %v", ra.Data, err)
	}

	// Concurrent creates of the same new ID in both tenants both succeed.
	for i := 0; i < 50; i++ {
		id := fmt.Sprintf("race-%d", i)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		for k, p := range []domain.Principal{pa, pb} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[k] = svc.CreateRecord(ctx, p, ds, "deals", id, map[string]any{"title": "race"})
			}()
		}
		close(start)
		wg.Wait()
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("concurrent create %s: %v / %v", id, errs[0], errs[1])
		}
	}
}
