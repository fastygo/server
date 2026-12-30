package memory

import (
	"context"
	"sort"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

var _ ports.QueryStore = (*Store)(nil)

func (s *Store) QueryRecords(ctx context.Context, datasetID, collection string, q domain.Query) (domain.Page, error) {
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Page{}, err
	}
	q, err := q.Normalize()
	if err != nil {
		return domain.Page{}, err
	}
	after, _ := q.After()
	release := s.enter(ctx)
	defer release()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.datasets[datasetID]; !ok {
		return domain.Page{}, domain.ErrNotFound
	}
	rows := s.records[datasetID][collection]
	ids := make([]string, 0, len(rows))
	for id, r := range rows {
		if id > after && q.Matches(r.Data) && domain.InTenant(ctx, datasetID, collection, r.Data) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	ids = ids[:min(len(ids), q.Limit+1)]
	out := make([]domain.Record, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneRecord(rows[id]))
	}
	return q.Paginate(out), nil
}
