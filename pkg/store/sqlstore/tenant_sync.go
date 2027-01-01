package sqlstore

import (
	"context"

	"github.com/fastygo/server/pkg/domain"
)

// tenantScoped reports whether ctx carries a tenant scope.
func tenantScoped(ctx context.Context) bool {
	_, ok := domain.TenantScopeFrom(ctx)
	return ok
}

// sharedCollection reports whether the tenant scope of ctx shares this collection.
func sharedCollection(ctx context.Context, datasetID, collection string) bool {
	scope, ok := domain.TenantScopeFrom(ctx)
	return ok && scope.FieldFor(datasetID, collection) == ""
}

// filterSnapshotForTenant drops records and tombstones outside the tenant scope of ctx.
// Tombstones written before deleted bodies were stored have unknown ownership and are
// omitted from tenant-scoped exports.
func (s *Store) filterSnapshotForTenant(ctx context.Context, snap *domain.Snapshot, tombData map[[2]string]map[string]any) error {
	if !tenantScoped(ctx) {
		return nil
	}
	for col, list := range snap.Collections {
		if err := domain.CheckTenantCollection(ctx, snap.DatasetID, col); err != nil {
			return err
		}
		kept := list[:0:0]
		for _, rec := range list {
			if domain.InTenant(ctx, snap.DatasetID, col, rec.Data) {
				kept = append(kept, rec)
			}
		}
		if len(kept) == 0 {
			delete(snap.Collections, col)
			continue
		}
		snap.Collections[col] = kept
	}
	kept := snap.Tombstones[:0:0]
	for _, tb := range snap.Tombstones {
		if err := domain.CheckTenantCollection(ctx, snap.DatasetID, tb.Collection); err != nil {
			return err
		}
		data := tombData[[2]string{tb.Collection, tb.ID}]
		if sharedCollection(ctx, snap.DatasetID, tb.Collection) || (data != nil && domain.InTenant(ctx, snap.DatasetID, tb.Collection, data)) {
			kept = append(kept, tb)
		}
	}
	snap.Tombstones = kept
	return nil
}

// lookupRecord returns a live record with public ID id regardless of tenant, and
// whether one exists. When several tenants use the ID, a row outside the tenant
// scope of ctx is returned only if the scope owns no row with that ID.
func (s *Store) lookupRecord(ctx context.Context, datasetID, collection, id string) (domain.Record, bool, error) {
	rows, err := s.rowsWithPublicID(ctx, "fastygo_records", datasetID, collection, id)
	if err != nil || len(rows) == 0 {
		return domain.Record{}, false, err
	}
	pick := rows[0]
	for _, r := range rows {
		if domain.InTenant(ctx, datasetID, collection, r.data) {
			pick = r
			break
		}
	}
	rec, err := s.scanStored(ctx, datasetID, collection, pick.storageID)
	return rec, err == nil, err
}

// guardTenantSnapshot rejects a tenant-scoped snapshot import that would read or
// change records of another tenant, and stamps imported records with the tenant.
// A foreign record is reported as not found, like every other cross-tenant access.
func (s *Store) guardTenantSnapshot(ctx context.Context, snap *domain.Snapshot) error {
	if !tenantScoped(ctx) {
		return nil
	}
	for _, col := range snap.CollectionNames() {
		if err := domain.CheckTenantCollection(ctx, snap.DatasetID, col); err != nil {
			return err
		}
		list := snap.Collections[col]
		for i, rec := range list {
			data, err := domain.StampTenant(ctx, snap.DatasetID, col, rec.Data)
			if err != nil {
				return err
			}
			list[i].Data = data
			if err := s.checkTenantOwnership(ctx, snap.DatasetID, col, rec.ID); err != nil {
				return err
			}
		}
	}
	for _, tb := range snap.Tombstones {
		if err := domain.CheckTenantCollection(ctx, snap.DatasetID, tb.Collection); err != nil {
			return err
		}
		if err := s.checkTenantOwnership(ctx, snap.DatasetID, tb.Collection, tb.ID); err != nil {
			return err
		}
	}
	return nil
}

// checkTenantOwnership fails when the stored record or tombstone with this ID
// belongs to another tenant or has unknown tenant ownership.
func (s *Store) checkTenantOwnership(ctx context.Context, datasetID, collection, id string) error {
	rec, found, err := s.lookupRecord(ctx, datasetID, collection, id)
	if err != nil {
		return err
	}
	if found {
		if !domain.InTenant(ctx, datasetID, collection, rec.Data) {
			return hiddenRecord(datasetID, collection, id)
		}
		return nil
	}
	tombs, err := s.rowsWithPublicID(ctx, "fastygo_tombstones", datasetID, collection, id)
	if err != nil || len(tombs) == 0 {
		return err
	}
	for _, t := range tombs {
		if t.data != nil && domain.InTenant(ctx, datasetID, collection, t.data) {
			return nil
		}
		if t.data == nil && sharedCollection(ctx, datasetID, collection) {
			return nil
		}
	}
	return hiddenRecord(datasetID, collection, id)
}

// conflictVisible reports whether a stored conflict belongs to the tenant scope of ctx.
func conflictVisible(ctx context.Context, c domain.SyncConflict) bool {
	if !tenantScoped(ctx) {
		return true
	}
	if err := domain.CheckTenantCollection(ctx, c.DatasetID, c.Collection); err != nil {
		return false
	}
	if !domain.InTenant(ctx, c.DatasetID, c.Collection, c.Local.Data) {
		return false
	}
	// A remote edit must not carry another tenant's data into this tenant's view.
	return c.RemoteDeleted || domain.InTenant(ctx, c.DatasetID, c.Collection, c.Remote.Data)
}
