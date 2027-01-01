package memory

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store"
)

var _ ports.RecordLister = (*Store)(nil)

// ListRecordsQuery lists records matching lq. Filters, predicates, tenant scope,
// ordering, and pagination are applied in that order.
func (s *Store) ListRecordsQuery(ctx context.Context, datasetID, collection string, lq domain.ListQuery) (domain.Page, error) {
	if len(lq.Predicates) == 0 && len(lq.OrderBy) == 0 && lq.Offset == 0 {
		return store.ListQuery(ctx, s.QueryRecords, datasetID, collection, lq)
	}
	if err := lq.ValidateFilters(); err != nil {
		return domain.Page{}, err
	}
	// Plain equality filters always address record data.
	for _, f := range lq.Filters {
		if f.Field != "" && !filterField.MatchString(f.Field) {
			return domain.Page{}, fmt.Errorf("%w: invalid filter field %q", domain.ErrValidation, f.Field)
		}
	}
	for _, f := range lq.FilterFieldsAll() {
		if !filterField.MatchString(f) && !domain.IsSystemTimeField(f) {
			return domain.Page{}, fmt.Errorf("%w: invalid filter field %q", domain.ErrValidation, f)
		}
	}
	if lq.Limit < 0 || lq.Limit > domain.MaxPageSize {
		return domain.Page{}, domain.ErrValidation
	}
	q, all, err := lq.Query()
	if err != nil {
		return domain.Page{}, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Page{}, err
	}
	release := s.enter(ctx)
	defer release()
	s.mu.RLock()
	defer s.mu.RUnlock()
	ds, ok := s.datasets[datasetID]
	if !ok {
		return domain.Page{}, domain.ErrNotFound
	}
	col, err := parseCollection(ds, collection)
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
	after, _ := q.After()
	rows := s.records[datasetID][collection]
	matched := make([]domain.Record, 0, len(rows))
	for _, r := range rows {
		if !useTopN && r.ID <= after {
			continue
		}
		if !domain.InTenant(ctx, datasetID, collection, r.Data) {
			continue
		}
		if !q.Matches(r.Data) {
			continue
		}
		okMatch := true
		for _, pred := range lq.Predicates {
			if !matchFilterTyped(pred, r, col) {
				okMatch = false
				break
			}
		}
		if okMatch {
			matched = append(matched, cloneRecord(r))
		}
	}

	if useTopN {
		sort.Slice(matched, func(i, j int) bool {
			for _, sf := range lq.OrderBy {
				var c int
				if domain.IsSystemTimeField(sf.Field) {
					ka := domain.TimeSortKey(domain.SystemTime(matched[i], sf.Field))
					kb := domain.TimeSortKey(domain.SystemTime(matched[j], sf.Field))
					c = compareNonNull(ka, kb)
					if sf.Desc {
						c = -c
					}
				} else {
					c = compareFieldValues(matched[i].Data[sf.Field], matched[j].Data[sf.Field], fieldTypeOf(col, sf.Field), sf.Desc)
				}
				if c != 0 {
					return c < 0
				}
			}
			return matched[i].ID < matched[j].ID
		})
		if lq.Offset >= len(matched) {
			return domain.Page{Records: []domain.Record{}}, nil
		}
		matched = matched[lq.Offset:]
		if !all && len(matched) > lq.Limit {
			matched = matched[:lq.Limit]
		}
		return domain.Page{Records: matched}, nil
	}

	sort.Slice(matched, func(i, j int) bool {
		return matched[i].ID < matched[j].ID
	})
	if all {
		return domain.Page{Records: matched}, nil
	}
	if len(matched) > lq.Limit+1 {
		matched = matched[:lq.Limit+1]
	}
	return domain.Query{Limit: lq.Limit}.Paginate(matched), nil
}

var filterField = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_-]{0,63}$")

func parseCollection(ds domain.Dataset, collection string) (*entity.Collection, error) {
	if len(ds.EntityModel) == 0 {
		return nil, nil
	}
	model, _, err := entity.NewGate().ParseAndValidate(ds.EntityModel)
	if err != nil {
		return nil, err
	}
	col, ok := model.CollectionByName(collection)
	if !ok {
		return nil, fmt.Errorf("%w: unknown collection %q", domain.ErrNotFound, collection)
	}
	return &col, nil
}

func fieldTypeOf(col *entity.Collection, field string) string {
	if col == nil {
		return ""
	}
	if fd, ok := col.ResolveField(field); ok {
		return fd.Type
	}
	return ""
}

func compareFieldValues(a, b any, fieldType string, desc bool) int {
	an := normalizeSortVal(a, fieldType)
	bn := normalizeSortVal(b, fieldType)
	if an == nil && bn == nil {
		return 0
	}
	if an == nil {
		return 1 // NULLs always last
	}
	if bn == nil {
		return -1
	}
	c := compareNonNull(an, bn)
	if desc {
		return -c
	}
	return c
}

func normalizeSortVal(v any, fieldType string) any {
	if v == nil {
		return nil
	}
	switch fieldType {
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil
		}
		return b
	case "integer", "money", "number", "decimal":
		f, ok := toNumericFloat(v, fieldType)
		if !ok {
			return nil
		}
		return f
	case "":
		switch x := v.(type) {
		case float64:
			return x
		case float32:
			return float64(x)
		case int:
			return float64(x)
		case int64:
			return float64(x)
		case bool:
			return x
		case string:
			return x
		default:
			return nil
		}
	default:
		s, ok := v.(string)
		if !ok {
			return nil
		}
		return s
	}
}

func toNumericFloat(v any, fieldType string) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	case string:
		if fieldType == "decimal" {
			f, err := strconv.ParseFloat(x, 64)
			if err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func typeRank(v any) int {
	switch v.(type) {
	case float64, int64:
		return 0
	case bool:
		return 1
	case string:
		return 2
	default:
		return 3
	}
}

func compareNonNull(a, b any) int {
	ra, rb := typeRank(a), typeRank(b)
	if ra != rb {
		if ra < rb {
			return -1
		}
		return 1
	}
	switch x := a.(type) {
	case float64:
		y := b.(float64)
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return 0
	case int64:
		y := b.(int64)
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return 0
	case bool:
		y := b.(bool)
		if x == y {
			return 0
		}
		if !x && y {
			return -1
		}
		return 1
	case string:
		y := b.(string)
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return 0
	}
	return 0
}
