package sqlstore

import (
	"context"
	"fmt"
	"strings"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store"
)

var _ ports.RecordLister = (*Store)(nil)

// ListRecordsQuery lists records matching lq. Filters, predicates, tenant scope,
// ordering, and pagination (cursor or offset/limit) are pushed down to SQL.
func (s *Store) ListRecordsQuery(ctx context.Context, datasetID, collection string, lq domain.ListQuery) (_ domain.Page, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if len(lq.Predicates) == 0 && len(lq.OrderBy) == 0 && lq.Offset == 0 {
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
	col, err := s.loadCollection(ctx, datasetID, collection)
	if err != nil {
		return domain.Page{}, err
	}
	if col != nil {
		if err := col.ValidateSortFields(lq.OrderBy); err != nil {
			return domain.Page{}, err
		}
		for _, pred := range lq.Predicates {
			if err := col.ValidateFilter(pred); err != nil {
				return domain.Page{}, err
			}
		}
	}
	useTopN := len(lq.OrderBy) > 0 || lq.Offset > 0
	idCol := s.binary("r.id")
	where := []string{"r.dataset_id = ?", "r.collection = ?"}
	args := []any{datasetID, collection}
	if !useTopN {
		after, _ := q.After()
		where = append(where, idCol+" > ?")
		args = append(args, after)
	}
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
				where = append(where, "r.id IN (SELECT e.record_id FROM fastygo_index_entries e WHERE e.dataset_id = ? AND e.collection = ? AND e.name = ? AND e.idx_key = ?)")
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
		cond, cargs, err := s.predicateSQL(pred, col)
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

	var orderByClause string
	if useTopN {
		orderParts := make([]string, 0, len(lq.OrderBy)*2+1)
		for _, sf := range lq.OrderBy {
			orderParts = append(orderParts, s.sortExprSQL(sf, col)...)
		}
		orderParts = append(orderParts, s.binary("COALESCE(r.public_id, r.id)")+" ASC")
		orderByClause = strings.Join(orderParts, ", ")
	} else {
		orderByClause = idCol + " ASC"
	}

	sqlText := "SELECT " + recordCols + " FROM fastygo_records r WHERE " + strings.Join(where, " AND ") + " ORDER BY " + orderByClause
	if useTopN {
		if !all {
			sqlText += " LIMIT ?"
			args = append(args, q.Limit)
		} else if lq.Offset > 0 {
			switch s.dialect.Name() {
			case "sqlite":
				sqlText += " LIMIT -1"
			case "mariadb":
				sqlText += " LIMIT 18446744073709551615"
			}
		}
		if lq.Offset > 0 {
			sqlText += " OFFSET ?"
			args = append(args, lq.Offset)
		}
	} else if !all {
		sqlText += " LIMIT ?"
		args = append(args, q.Limit+1)
	}

	rows, err := s.queryRecords(ctx, sqlText, args...)
	if err != nil {
		return domain.Page{}, err
	}
	if rows == nil {
		rows = []domain.Record{}
	}
	if all || useTopN {
		return domain.Page{Records: rows}, nil
	}
	return q.Paginate(rows), nil
}

func (s *Store) sortExprSQL(sf domain.SortField, col *entity.Collection) []string {
	dir := "ASC"
	if sf.Desc {
		dir = "DESC"
	}
	if domain.IsSystemTimeField(sf.Field) {
		return []string{s.systemTimeKeySQL(sf.Field) + " " + dir}
	}
	fieldType := ""
	if col != nil {
		if fd, ok := col.ResolveField(sf.Field); ok {
			fieldType = fd.Type
		}
	}
	if fieldType != "" {
		var expr string
		switch {
		case fieldType == "boolean":
			expr = s.boolIntExpr(sf.Field)
		case entity.IsNumericType(fieldType):
			expr = s.numExpr(sf.Field, fieldType)
		default:
			expr = s.textCollateExpr(sf.Field)
		}
		return []string{"(" + expr + " IS NULL) ASC", expr + " " + dir}
	}
	num := s.numExpr(sf.Field, "")
	txt := s.textCollateExpr(sf.Field)
	b := s.boolIntExpr(sf.Field)
	isNull := "(" + num + " IS NULL AND " + txt + " IS NULL AND " + b + " IS NULL)"
	return []string{
		isNull + " ASC",
		"(" + num + " IS NULL) ASC",
		num + " " + dir,
		"(" + b + " IS NULL) ASC",
		b + " " + dir,
		txt + " " + dir,
	}
}
