package memory

import (
	"context"
	"fmt"
	"sort"
	"strconv"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/ports"
)

var _ ports.RecordAggregator = (*Store)(nil)

// Aggregate computes SQL-equivalent aggregations in memory.
// Tenant scopes carried by ctx apply before filtering, grouping, and metrics.
func (s *Store) Aggregate(ctx context.Context, datasetID, collection string, spec domain.AggregateSpec) (domain.AggregateResult, error) {
	if err := spec.Validate(); err != nil {
		return domain.AggregateResult{}, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.AggregateResult{}, err
	}
	release := s.enter(ctx)
	defer release()
	s.mu.RLock()
	defer s.mu.RUnlock()
	ds, ok := s.datasets[datasetID]
	if !ok {
		return domain.AggregateResult{}, domain.ErrNotFound
	}
	col, err := parseCollection(ds, collection)
	if err != nil {
		return domain.AggregateResult{}, err
	}
	if col != nil {
		if err := col.ValidateAggregateSpec(spec); err != nil {
			return domain.AggregateResult{}, err
		}
	}

	rows := s.records[datasetID][collection]
	matched := make([]domain.Record, 0, len(rows))
	for _, r := range rows {
		if !domain.InTenant(ctx, datasetID, collection, r.Data) {
			continue
		}
		if spec.Where != nil && !matchFilterTyped(*spec.Where, r, col) {
			continue
		}
		matched = append(matched, r)
	}

	groups := spec.EffectiveGroups()
	if len(groups) == 0 {
		metrics := computeMetrics(matched, spec.Metrics, col)
		return domain.AggregateResult{
			Rows: []domain.AggregateRow{{Metrics: metrics}},
		}, nil
	}

	type groupBucket struct {
		keys    []any
		records []domain.Record
	}
	buckets := make(map[string]*groupBucket)
	orderKeys := make([]string, 0)
	for _, r := range matched {
		keys := make([]any, len(groups))
		sig := ""
		for i, grp := range groups {
			g := grp.Field
			var kv any
			if domain.IsSystemTimeField(g) {
				kv = domain.BucketStart(domain.SystemTime(r, g), grp.Bucket)
			} else {
				kv = extractGroupVal(r.Data[g], fieldTypeOf(col, g))
			}
			keys[i] = kv
			if i > 0 {
				sig += "\x00"
			}
			sig += groupKeySig(kv)
		}
		b, exists := buckets[sig]
		if !exists {
			b = &groupBucket{keys: keys}
			buckets[sig] = b
			orderKeys = append(orderKeys, sig)
		}
		b.records = append(b.records, r)
	}

	// Sort keys: unbucketed system timestamps sort chronologically, not by raw RFC3339Nano text.
	sortKey := func(row domain.AggregateRow, grp domain.AggregateGroup) any {
		v := row.Group[grp.Key()]
		if sv, ok := v.(string); ok && grp.Bucket == "" && domain.IsSystemTimeField(grp.Field) {
			if t, err := domain.ParseFilterTime(sv); err == nil {
				return domain.TimeSortKey(t)
			}
		}
		return v
	}

	outRows := make([]domain.AggregateRow, 0, len(orderKeys))
	for _, sig := range orderKeys {
		b := buckets[sig]
		gm := make(map[string]any, len(groups))
		for i, g := range groups {
			gm[g.Key()] = b.keys[i]
		}
		outRows = append(outRows, domain.AggregateRow{
			Group:   gm,
			Metrics: computeMetrics(b.records, spec.Metrics, col),
		})
	}

	groupSet := make(map[string]bool, len(groups))
	for _, g := range groups {
		groupSet[g.Key()] = true
	}
	sort.Slice(outRows, func(i, j int) bool {
		ordered := make(map[string]bool, len(groups))
		for _, ob := range spec.OrderBy {
			var va, vb any
			if groupSet[ob.Field] {
				va = outRows[i].Group[ob.Field]
				vb = outRows[j].Group[ob.Field]
				for _, grp := range groups {
					if grp.Key() == ob.Field {
						va, vb = sortKey(outRows[i], grp), sortKey(outRows[j], grp)
					}
				}
				ordered[ob.Field] = true
			} else {
				va = outRows[i].Metrics[ob.Field]
				vb = outRows[j].Metrics[ob.Field]
			}
			if c := compareAggValues(va, vb, ob.Desc); c != 0 {
				return c < 0
			}
		}
		for _, grp := range groups {
			g := grp.Key()
			if ordered[g] {
				continue
			}
			if c := compareAggValues(sortKey(outRows[i], grp), sortKey(outRows[j], grp), false); c != 0 {
				return c < 0
			}
		}
		return false
	})

	limit := spec.NormalizedLimit()
	if len(outRows) > limit {
		outRows = outRows[:limit]
	}
	return domain.AggregateResult{Rows: outRows}, nil
}

func matchFilterTyped(f domain.Filter, rec domain.Record, col *entity.Collection) bool {
	exceeded := false
	matched := matchFilterTypedDepth(f, rec, col, 0, &exceeded)
	return matched && !exceeded
}

func matchFilterTypedDepth(f domain.Filter, rec domain.Record, col *entity.Collection, depth int, exceeded *bool) bool {
	if depth > domain.MaxFilterDepth {
		*exceeded = true
		return false
	}
	data := rec.Data
	op := f.Op
	if op == "" {
		op = domain.OpEq
	}
	switch op {
	case domain.OpAnd:
		for _, c := range f.Children {
			if !matchFilterTypedDepth(c, rec, col, depth+1, exceeded) {
				return false
			}
		}
		return len(f.Children) > 0
	case domain.OpOr:
		for _, c := range f.Children {
			if matchFilterTypedDepth(c, rec, col, depth+1, exceeded) {
				return true
			}
		}
		return false
	case domain.OpNot:
		if f.Child == nil {
			return false
		}
		return !matchFilterTypedDepth(*f.Child, rec, col, depth+1, exceeded)
	}
	if domain.IsSystemTimeField(f.Field) {
		return domain.MatchSystemTimeFilter(f, domain.SystemTime(rec, f.Field))
	}
	switch op {
	case domain.OpLt, domain.OpLte, domain.OpGt, domain.OpGte:
		ft := fieldTypeOf(col, f.Field)
		if ft == "decimal" {
			v, ok := data[f.Field]
			if !ok || v == nil {
				return false
			}
			num, ok := toNumericFloat(v, ft)
			if !ok {
				return false
			}
			bound, err := strconv.ParseFloat(f.Value, 64)
			if err != nil {
				return false
			}
			switch op {
			case domain.OpLt:
				return num < bound
			case domain.OpLte:
				return num <= bound
			case domain.OpGt:
				return num > bound
			case domain.OpGte:
				return num >= bound
			}
		}
		return f.Matches(data)
	default:
		return f.Matches(data)
	}
}

func extractGroupVal(v any, fieldType string) any {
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
	case "integer", "money":
		f, ok := toNumericFloat(v, fieldType)
		if !ok {
			return nil
		}
		return int64(f)
	case "number", "decimal":
		f, ok := toNumericFloat(v, fieldType)
		if !ok {
			return nil
		}
		return f
	case "":
		switch x := v.(type) {
		case string:
			return x
		case bool:
			return strconv.FormatBool(x)
		case float64:
			return strconv.FormatFloat(x, 'f', -1, 64)
		case int:
			return strconv.Itoa(x)
		case int64:
			return strconv.FormatInt(x, 10)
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

func groupKeySig(v any) string {
	if v == nil {
		return "N:"
	}
	switch x := v.(type) {
	case bool:
		if x {
			return "B:1"
		}
		return "B:0"
	case int64:
		return "I:" + strconv.FormatInt(x, 10)
	case float64:
		return "F:" + strconv.FormatFloat(x, 'g', 17, 64)
	case string:
		return "S:" + x
	default:
		return fmt.Sprintf("O:%v", x)
	}
}

func computeMetrics(records []domain.Record, metrics []domain.AggregateMetric, col *entity.Collection) map[string]any {
	out := make(map[string]any, len(metrics))
	for _, m := range metrics {
		ft := fieldTypeOf(col, m.Field)
		switch m.Op {
		case domain.AggCount:
			if m.Field == "" || m.Field == "*" {
				out[m.Alias] = int64(len(records))
				continue
			}
			var n int64
			for _, r := range records {
				if v, ok := r.Data[m.Field]; ok && v != nil {
					n++
				}
			}
			out[m.Alias] = n
		case domain.AggSum, domain.AggAvg:
			var sum float64
			var n int64
			for _, r := range records {
				v, ok := r.Data[m.Field]
				if !ok || v == nil {
					continue
				}
				f, ok := toNumericFloat(v, ft)
				if !ok {
					continue
				}
				sum += f
				n++
			}
			if n == 0 {
				out[m.Alias] = nil
			} else if m.Op == domain.AggSum {
				out[m.Alias] = sum
			} else {
				out[m.Alias] = sum / float64(n)
			}
		case domain.AggMin, domain.AggMax:
			var best any
			for _, r := range records {
				v, ok := r.Data[m.Field]
				if !ok || v == nil {
					continue
				}
				val := extractMinMaxVal(v, ft)
				if val == nil {
					continue
				}
				if best == nil {
					best = val
					continue
				}
				c := compareNonNull(val, best)
				if (m.Op == domain.AggMin && c < 0) || (m.Op == domain.AggMax && c > 0) {
					best = val
				}
			}
			out[m.Alias] = best
		}
	}
	return out
}

func extractMinMaxVal(v any, fieldType string) any {
	switch {
	case fieldType == "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil
		}
		return b
	case entity.IsNumericType(fieldType):
		f, ok := toNumericFloat(v, fieldType)
		if !ok {
			return nil
		}
		return f
	case fieldType == "":
		return extractGroupVal(v, "")
	default:
		s, ok := v.(string)
		if !ok {
			return nil
		}
		return s
	}
}

func compareAggValues(a, b any, desc bool) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return 1 // NULLs always last
	}
	if b == nil {
		return -1
	}
	c := compareNonNull(a, b)
	if desc {
		return -c
	}
	return c
}
