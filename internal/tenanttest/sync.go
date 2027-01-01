package tenanttest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

const syncTenantModel = `{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"crm","collections":[{"name":"deals","fields":[{"name":"title","type":"string"},{"name":"tenant_id","type":"string"}]}]}`

func syncIDs(snap domain.Snapshot) map[string]bool {
	out := map[string]bool{}
	for _, list := range snap.Collections {
		for _, r := range list {
			out[r.ID] = true
		}
	}
	return out
}

func tombIDs(snap domain.Snapshot) map[string]bool {
	out := map[string]bool{}
	for _, tb := range snap.Tombstones {
		out[tb.ID] = true
	}
	return out
}

// RunTenantSync checks that snapshot export and import, sync conflicts, and
// conflict resolution never expose or change another tenant's data.
func RunTenantSync(t *testing.T, open func(*testing.T) ports.Store) {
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
	const ds = "tsync"
	_, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: ds, Name: ds, EntityModel: json.RawMessage(syncTenantModel)})
	must(err)
	t.Cleanup(func() { _ = st.DeleteDataset(context.Background(), ds) })
	caps := []domain.Capability{domain.CapSnapshotRead, domain.CapSnapshotWrite, domain.CapPIIRead, domain.CapRecordsRead, domain.CapRecordsWrite}
	pa := domain.WithTenant(domain.NewTokenPrincipal("a", caps...), "a")
	pb := domain.WithTenant(domain.NewTokenPrincipal("b", caps...), "b")
	for _, tn := range []string{"a", "b"} {
		_, err := svc.CreateRecord(ctx, admin, ds, "deals", "d-"+tn, map[string]any{"title": tn, "tenant_id": tn})
		must(err)
		_, err = svc.CreateRecord(ctx, admin, ds, "deals", "gone-"+tn, map[string]any{"title": tn, "tenant_id": tn})
		must(err)
		_, err = svc.DeleteRecord(ctx, admin, ds, "deals", "gone-"+tn)
		must(err)
	}

	// Export: each tenant sees only its own records and tombstones.
	for _, tc := range []struct {
		p          domain.Principal
		own, other string
	}{{pa, "a", "b"}, {pb, "b", "a"}} {
		snap, err := svc.ExportSnapshot(ctx, tc.p, ds, 0)
		must(err)
		ids, tombs := syncIDs(snap), tombIDs(snap)
		if !ids["d-"+tc.own] || ids["d-"+tc.other] {
			t.Fatalf("tenant %s export records: %v", tc.own, ids)
		}
		if !tombs["gone-"+tc.own] || tombs["gone-"+tc.other] {
			t.Fatalf("tenant %s export tombstones: %v", tc.own, tombs)
		}
	}
	full, err := svc.ExportSnapshot(ctx, admin, ds, 0)
	must(err)
	if ids := syncIDs(full); !ids["d-a"] || !ids["d-b"] {
		t.Fatalf("unscoped export lost records: %v", ids)
	}
	if tombs := tombIDs(full); !tombs["gone-a"] || !tombs["gone-b"] {
		t.Fatalf("unscoped export lost tombstones: %v", tombs)
	}

	now := time.Now().UTC()
	mk := func(id, title, tenant string, version int64) domain.Record {
		return domain.Record{ID: id, DatasetID: ds, Collection: "deals", Version: version, Data: map[string]any{"title": title, "tenant_id": tenant}, CreatedAt: now, UpdatedAt: now}
	}
	importSnap := func(recs []domain.Record, tbs []domain.Tombstone) domain.Snapshot {
		s := full
		s.Collections = map[string][]domain.Record{}
		if len(recs) > 0 {
			s.Collections["deals"] = recs
		}
		s.Tombstones = tbs
		return s
	}

	// Import: tenant a cannot overwrite or delete tenant b's record.
	if err := svc.ApplySnapshot(ctx, pa, importSnap([]domain.Record{mk("d-b", "hacked", "a", 7)}, nil)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign overwrite: %v", err)
	}
	if err := svc.ApplySnapshot(ctx, pa, importSnap(nil, []domain.Tombstone{{Collection: "deals", ID: "d-b", Revision: 9, Version: 9, DeletedAt: now}})); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign delete: %v", err)
	}
	// Import: tenant a cannot write a record naming tenant b.
	if err := svc.ApplySnapshot(ctx, pa, importSnap([]domain.Record{mk("new-b", "b", "b", 1)}, nil)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("import naming another tenant: %v", err)
	}
	rb, err := svc.GetRecord(ctx, admin, ds, "deals", "d-b")
	must(err)
	if rb.Data["title"] != "b" || rb.Version != 1 {
		t.Fatalf("tenant b record changed: %+v", rb)
	}
	if _, err := svc.GetRecord(ctx, admin, ds, "deals", "new-b"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign-named record imported: %v", err)
	}

	// Import: tenant a can add its own records; a missing tenant is stamped.
	unstamped := mk("new-a", "a", "", 1)
	delete(unstamped.Data, "tenant_id")
	must(svc.ApplySnapshot(ctx, pa, importSnap([]domain.Record{unstamped}, nil)))
	ra, err := svc.GetRecord(ctx, pa, ds, "deals", "new-a")
	must(err)
	if ra.Data["tenant_id"] != "a" {
		t.Fatalf("imported record not stamped: %+v", ra)
	}
	// Tenant a can delete its own record through a tombstone.
	must(svc.ApplySnapshot(ctx, pa, importSnap(nil, []domain.Tombstone{{Collection: "deals", ID: "new-a", Revision: 9, Version: 9, DeletedAt: now}})))
	if _, err := svc.GetRecord(ctx, admin, ds, "deals", "new-a"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("own tombstone not applied: %v", err)
	}
	snap, err := svc.ExportSnapshot(ctx, pa, ds, 0)
	must(err)
	if tombs := tombIDs(snap); !tombs["new-a"] || tombs["gone-b"] {
		t.Fatalf("tenant a tombstones after own delete: %v", tombs)
	}

	// A tombstone import for an ID deleted by another tenant is rejected.
	if err := svc.ApplySnapshot(ctx, pb, importSnap(nil, []domain.Tombstone{{Collection: "deals", ID: "gone-a", Revision: 20, Version: 20, DeletedAt: now}})); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("tenant b tombstone over tenant a deletion: %v", err)
	}
	// A tombstone for an ID nobody stored is accepted and stays private to the tenant.
	must(svc.ApplySnapshot(ctx, pb, importSnap(nil, []domain.Tombstone{{Collection: "deals", ID: "never", Revision: 21, Version: 21, DeletedAt: now}})))
	snap, err = svc.ExportSnapshot(ctx, pb, ds, 0)
	must(err)
	if !tombIDs(snap)["never"] {
		t.Fatalf("tenant b misses its own tombstone: %v", tombIDs(snap))
	}
	snap, err = svc.ExportSnapshot(ctx, pa, ds, 0)
	must(err)
	if tombIDs(snap)["never"] {
		t.Fatalf("tenant a sees tenant b tombstone: %v", tombIDs(snap))
	}

	// Conflicts: create one conflict per tenant with an unscoped import.
	cur, err := svc.ExportSnapshot(ctx, admin, ds, 0)
	must(err)
	versions := map[string]int64{}
	for _, r := range cur.Collections["deals"] {
		versions[r.ID] = r.Version
	}
	for _, tn := range []string{"a", "b"} {
		s := cur
		s.Collections = map[string][]domain.Record{"deals": {mk("d-"+tn, "remote-"+tn, tn, versions["d-"+tn])}}
		s.Tombstones = nil
		if err := svc.ApplySnapshot(ctx, admin, s); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("expected conflict for %s: %v", tn, err)
		}
	}
	all, err := svc.SyncConflicts(ctx, admin, ds)
	must(err)
	if len(all) != 2 {
		t.Fatalf("unscoped conflicts: %+v", all)
	}
	for _, tc := range []struct {
		p          domain.Principal
		own, other string
	}{{pa, "a", "b"}, {pb, "b", "a"}} {
		list, err := svc.SyncConflicts(ctx, tc.p, ds)
		must(err)
		if len(list) != 1 || list[0].ID != "d-"+tc.own {
			t.Fatalf("tenant %s conflicts: %+v", tc.own, list)
		}
		if err := svc.ResolveSyncConflict(ctx, tc.p, ds, "deals", "d-"+tc.other); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("tenant %s resolved foreign conflict: %v", tc.own, err)
		}
	}
	list, err := svc.SyncConflicts(ctx, pb, ds)
	must(err)
	if len(list) != 1 {
		t.Fatalf("foreign resolve removed tenant b conflict: %+v", list)
	}
	must(svc.ResolveSyncConflict(ctx, pb, ds, "deals", "d-b"))
	list, err = svc.SyncConflicts(ctx, admin, ds)
	must(err)
	if len(list) != 1 || list[0].ID != "d-a" {
		t.Fatalf("after tenant b resolve: %+v", list)
	}
}
