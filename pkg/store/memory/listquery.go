package memory

import (
	"context"
	"fmt"
	"regexp"
	"sort"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store"
)

var _ ports.RecordLister = (*Store)(nil)

// ListRecordsQuery lists records matching lq. Filters and the tenant scope of ctx
// are applied before pagination.
func (s *Store) ListRecordsQuery(ctx context.Context, datasetID, collection string, lq domain.ListQuery) (domain.Page, error) {
	if len(lq.Predicates) == 0 {
		return store.ListQuery(ctx, s.QueryRecords, datasetID, collection, lq)
	}
	if err := lq.ValidateFilters(); err != nil {
		return domain.Page{}, err
	}
	for _, f := range lq.FilterFieldsAll() {
		if !filterField.MatchString(f) {
			return domain.Page{}, fmt.Errorf("%w: invalid filter field %q", domain.ErrValidation, f)
		}
	}
	if lq.Limit < 0 || lq.Limit > domain.MaxPageSize {
		return domain.Page{}, domain.ErrValidation
	}
	q, _, err := lq.Query()
	if err != nil {
		return domain.Page{}, err
	}
	after, _ := q.After()
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Page{}, err
	}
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
		if id > after && lq.MatchesList(r.Data) && domain.InTenant(ctx, datasetID, collection, r.Data) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	all := lq.Limit == 0
	limit := lq.Limit
	if all {
		limit = len(ids)
	}
	end := min(len(ids), limit+1)
	if all {
		end = len(ids)
	}
	out := make([]domain.Record, 0, end)
	for _, id := range ids[:end] {
		out = append(out, cloneRecord(rows[id]))
	}
	if all {
		return domain.Page{Records: out}, nil
	}
	pageQ := domain.Query{Limit: limit}
	return pageQ.Paginate(out), nil
}

var filterField = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
