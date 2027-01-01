package memory

import (
	"context"
	"fmt"
	"maps"
	"sort"

	"github.com/fastygo/server/pkg/domain"
)

func cloneConflict(c domain.SyncConflict) domain.SyncConflict {
	c.Local, c.Remote = storeRecord(c.Local), storeRecord(c.Remote)
	return c
}

func (s *Store) recordConflicts(list []domain.SyncConflict) {
	for _, c := range list {
		if s.conflicts[c.DatasetID] == nil {
			s.conflicts[c.DatasetID] = make(map[string]domain.SyncConflict)
		}
		s.conflicts[c.DatasetID][c.Collection+"/"+c.ID] = cloneConflict(c)
	}
}

func (s *Store) RecordSyncConflicts(ctx context.Context, conflicts []domain.SyncConflict) error {
	release := s.enter(ctx)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recordConflicts(conflicts)
	return nil
}

func (s *Store) ListSyncConflicts(ctx context.Context, datasetID string) ([]domain.SyncConflict, error) {
	release := s.enter(ctx)
	defer release()
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.SyncConflict, 0, len(s.conflicts[datasetID]))
	for _, c := range s.conflicts[datasetID] {
		if conflictVisible(ctx, c) {
			out = append(out, cloneConflict(c))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Collection != out[j].Collection {
			return out[i].Collection < out[j].Collection
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *Store) ResolveSyncConflict(ctx context.Context, datasetID, collection, id string) error {
	release := s.enter(ctx)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	key := collection + "/" + id
	c, ok := s.conflicts[datasetID][key]
	if !ok || !conflictVisible(ctx, c) {
		return fmt.Errorf("%w: sync conflict %s/%s", domain.ErrNotFound, collection, id)
	}
	delete(s.conflicts[datasetID], key)
	if local, ok := s.records[datasetID][collection][id]; ok {
		if next, changed := domain.ResolveRecord(local, c); changed {
			ds := s.datasets[datasetID]
			ds.Revision++
			ds.UpdatedAt = next.UpdatedAt
			s.datasets[datasetID] = ds
			next.Revision = ds.Revision
			s.records[datasetID][collection][id] = storeRecord(next)
		}
	}
	return nil
}

func cloneConflicts(in map[string]map[string]domain.SyncConflict) map[string]map[string]domain.SyncConflict {
	out := make(map[string]map[string]domain.SyncConflict, len(in))
	for k, v := range in {
		out[k] = maps.Clone(v)
	}
	return out
}
