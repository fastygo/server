package sqlstore

import (
	"context"
	"fmt"
	"strings"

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
	return s.listPredicates(ctx, datasetID, collection, lq)
}

func (s *Store) listPredicates(ctx context.Context, datasetID, collection string, lq domain.ListQuery) (domain.Page, error) {
	if lq.Limit < 0 || lq.Limit > domain.MaxPageSize {
		return domain.Page{}, fmt.Errorf("%w: limit must be between 1 and %d", domain.ErrValidation, domain.MaxPageSize)
	}
	q, all, err := lq.Query()
	if err != nil {
		return domain.Page{}, err
	}
	if _, err := s.GetDataset(ctx, datasetID); err != nil {
		return domain.Page{}, err
	}
	after, _ := q.After()
	idCol := s.binary("r.id")
	where := []string{"r.dataset_id = ?", "r.collection = ?", idCol + " > ?"}
	args := []any{datasetID, collection, after}
	if len(q.Filter) > 0 {
		specs, err := s.indexes(ctx, datasetID, collection)
		if err != nil {
			return domain.Page{}, err
		}
		for _, f := range q.FilterFields() {
			want := q.Filter[f]
			if spec, ok := plainIndex(specs, f); ok {
				if want == "" {
					return domain.Page{Records: []domain.Record{}}, nil
				}
				key, valid := spec.LookupKey(want)
				if !valid {
					return domain.Page{Records: []domain.Record{}}, nil
				}
				where = append(where, `r.id IN (SELECT e.record_id FROM fastygo_index_entries e
					WHERE e.dataset_id = ? AND e.collection = ? AND e.name = ? AND e.idx_key = ?)`)
				args = append(args, datasetID, collection, spec.Name, key)
				continue
			}
			if !jsonField.MatchString(f) {
				return domain.Page{}, fmt.Errorf("%w: invalid filter field %q", domain.ErrValidation, f)
			}
			cond, cargs := s.jsonEquals(f, want)
			where = append(where, cond)
			args = append(args, cargs...)
		}
	}
	for _, pred := range lq.Predicates {
		if !jsonField.MatchString(pred.Field) {
			return domain.Page{}, fmt.Errorf("%w: invalid filter field %q", domain.ErrValidation, pred.Field)
		}
		cond, cargs, err := s.predicateSQL(pred)
		if err != nil {
			return domain.Page{}, err
		}
		where = append(where, cond)
		args = append(args, cargs...)
	}
	if cond, targs, err := s.tenantCond(ctx, datasetID, collection); err != nil {
		return domain.Page{}, err
	} else if cond != "" {
		where = append(where, cond)
		args = append(args, targs...)
	}
	sqlText := "SELECT " + recordCols + " FROM fastygo_records r WHERE " + strings.Join(where, " AND ") + " ORDER BY " + idCol + " ASC"
	if !all {
		sqlText += " LIMIT ?"
		args = append(args, q.Limit+1)
	}
	rows, err := s.queryRecords(ctx, sqlText, args...)
	if err != nil {
		return domain.Page{}, err
	}
	if all {
		if rows == nil {
			rows = []domain.Record{}
		}
		return domain.Page{Records: rows}, nil
	}
	return q.Paginate(rows), nil
}
