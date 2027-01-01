package memory

import (
	"context"

	"github.com/fastygo/server/pkg/domain"
)

func cloneTombData(in map[string]map[[2]string]map[string]any) map[string]map[[2]string]map[string]any {
	out := make(map[string]map[[2]string]map[string]any, len(in))
	for ds, m := range in {
		cp := make(map[[2]string]map[string]any, len(m))
		for k, v := range m {
			cp[k] = cloneData(v)
		}
		out[ds] = cp
	}
	return out
}

func cloneData(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *Store) putTombData(datasetID, collection, id string, data map[string]any) {
	if data == nil {
		return
	}
	if s.tombData[datasetID] == nil {
		s.tombData[datasetID] = map[[2]string]map[string]any{}
	}
	s.tombData[datasetID][[2]string{collection, id}] = cloneData(data)
}

func tenantScoped(ctx context.Context) bool {
	_, ok := domain.TenantScopeFrom(ctx)
	return ok
}

func sharedCollection(ctx context.Context, datasetID, collection string) bool {
	scope, ok := domain.TenantScopeFrom(ctx)
	return ok && scope.FieldFor(datasetID, collection) == ""
}

// filterSnapshotForTenant drops records and tombstones outside the tenant scope of ctx.
func (s *Store) filterSnapshotForTenant(ctx context.Context, snap *domain.Snapshot) error {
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
		data := s.tombData[snap.DatasetID][[2]string{tb.Collection, tb.ID}]
		if sharedCollection(ctx, snap.DatasetID, tb.Collection) || (data != nil && domain.InTenant(ctx, snap.DatasetID, tb.Collection, data)) {
			kept = append(kept, tb)
		}
	}
	snap.Tombstones = kept
	return nil
}

// guardTenantSnapshot rejects a tenant-scoped import that would read or change
// records of another tenant, and stamps imported records with the tenant.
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

func (s *Store) checkTenantOwnership(ctx context.Context, datasetID, collection, id string) error {
	found := false
	for _, rec := range s.records[datasetID][collection] {
		if rec.ID != id {
			continue
		}
		found = true
		if domain.InTenant(ctx, datasetID, collection, rec.Data) {
			return nil
		}
	}
	if found {
		return domain.ErrNotFound
	}
	for _, tb := range s.tombstones[datasetID] {
		if tb.Collection != collection || tb.ID != id {
			continue
		}
		data := s.tombData[datasetID][[2]string{collection, id}]
		if sharedCollection(ctx, datasetID, collection) {
			return nil
		}
		if data == nil || !domain.InTenant(ctx, datasetID, collection, data) {
			return domain.ErrNotFound
		}
		return nil
	}
	return nil
}

func conflictVisible(ctx context.Context, c domain.SyncConflict) bool {
	if !tenantScoped(ctx) {
		return true
	}
	if domain.CheckTenantCollection(ctx, c.DatasetID, c.Collection) != nil {
		return false
	}
	if !domain.InTenant(ctx, c.DatasetID, c.Collection, c.Local.Data) {
		return false
	}
	return c.RemoteDeleted || domain.InTenant(ctx, c.DatasetID, c.Collection, c.Remote.Data)
}
