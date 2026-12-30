package memory

import (
	"context"
	"fmt"
	"maps"
	"sort"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

var _ ports.IndexStore = (*Store)(nil)

type indexSet map[string]map[string]domain.IndexSpec // dataset -> collection/name -> spec

func (set indexSet) clone() indexSet {
	out := make(indexSet, len(set))
	for ds, m := range set {
		out[ds] = maps.Clone(m)
	}
	return out
}

func (s *Store) EnsureIndex(ctx context.Context, datasetID string, spec domain.IndexSpec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	release := s.enter(ctx)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.datasets[datasetID]; !ok {
		return domain.ErrNotFound
	}
	if err := checkUnique(spec, s.records[datasetID][spec.Collection]); err != nil {
		return err
	}
	if s.indexDefs[datasetID] == nil {
		s.indexDefs[datasetID] = map[string]domain.IndexSpec{}
	}
	s.indexDefs[datasetID][spec.Collection+"/"+spec.Name] = spec
	return nil
}

func (s *Store) GetIndex(ctx context.Context, datasetID, collection, name string) (domain.IndexSpec, error) {
	release := s.enter(ctx)
	defer release()
	s.mu.RLock()
	defer s.mu.RUnlock()
	spec, ok := s.indexDefs[datasetID][collection+"/"+name]
	if !ok {
		return domain.IndexSpec{}, fmt.Errorf("%w: index %q", domain.ErrNotFound, name)
	}
	return spec, nil
}

func (s *Store) LookupIndex(ctx context.Context, datasetID, collection, name, key string) ([]domain.Record, error) {
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return nil, err
	}
	release := s.enter(ctx)
	defer release()
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []domain.Record{}
	spec, ok := s.indexDefs[datasetID][collection+"/"+name]
	if !ok {
		return out, nil
	}
	for _, r := range s.records[datasetID][collection] {
		if k, ok := spec.Key(r.Data); ok && k == key && domain.InTenant(ctx, datasetID, collection, r.Data) {
			out = append(out, cloneRecord(r))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func checkUnique(spec domain.IndexSpec, rows map[string]domain.Record) error {
	if !spec.Unique {
		return nil
	}
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		k, ok := spec.Key(r.Data)
		if !ok {
			continue
		}
		if seen[k] {
			return fmt.Errorf("%w: unique index %q on %q", domain.ErrDuplicate, spec.Name, spec.Collection)
		}
		seen[k] = true
	}
	return nil
}

func (s *Store) checkRecordUnique(rec domain.Record) error {
	for _, spec := range s.indexDefs[rec.DatasetID] {
		if !spec.Unique || spec.Collection != rec.Collection {
			continue
		}
		k, ok := spec.Key(rec.Data)
		if !ok {
			continue
		}
		for id, other := range s.records[rec.DatasetID][rec.Collection] {
			if ok2, hit := spec.Key(other.Data); hit && id != rec.ID && ok2 == k {
				return fmt.Errorf("%w: unique index %q on %q", domain.ErrDuplicate, spec.Name, spec.Collection)
			}
		}
	}
	return nil
}

func (s *Store) checkAllUnique(datasetID string, cols map[string]map[string]domain.Record) error {
	for _, spec := range s.indexDefs[datasetID] {
		if err := checkUnique(spec, cols[spec.Collection]); err != nil {
			return err
		}
	}
	return nil
}
