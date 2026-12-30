package memory

import (
	"context"
	"sort"

	"github.com/fastygo/server/pkg/domain"
)

// ListIndexes returns the indexes declared on a dataset.
func (s *Store) ListIndexes(ctx context.Context, datasetID string) ([]domain.IndexSpec, error) {
	release := s.enter(ctx)
	defer release()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.datasets[datasetID]; !ok {
		return nil, domain.ErrNotFound
	}
	out := []domain.IndexSpec{}
	for _, spec := range s.indexDefs[datasetID] {
		out = append(out, spec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Collection != out[j].Collection {
			return out[i].Collection < out[j].Collection
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// DropIndex removes an index definition. Missing indexes are ignored.
func (s *Store) DropIndex(ctx context.Context, datasetID, collection, name string) error {
	release := s.enter(ctx)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.indexDefs[datasetID], collection+"/"+name)
	return nil
}
