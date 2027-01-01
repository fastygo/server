package sqlstore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/ports"
)

var _ ports.RecordAggregator = (*Store)(nil)

type aggValKind int

const (
	aggKindCount aggValKind = iota
	aggKindInt
	aggKindFloat
	aggKindBool
	aggKindText
)

func (s *Store) loadCollection(ctx context.Context, datasetID, collection string) (*entity.Collection, error) {
	ds, err := s.GetDataset(ctx, datasetID)
	if err != nil {
		return nil, err
	}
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

// Aggregate executes a SQL-pushed aggregation query over a collection.
// Tenant scopes carried by ctx apply before filtering, grouping, and metrics.
func (s *Store) Aggregate(ctx context.Context, datasetID, collection string, spec domain.AggregateSpec) (domain.AggregateResult, error) {
	if err := spec.Validate(); err != nil {
		return domain.AggregateResult{}, err
	}
	col, err := s.loadCollection(ctx, datasetID, collection)
	if err != nil {
		return domain.AggregateResult{}, err
	}
	if col != nil {
		if err := col.ValidateAggregateSpec(spec); err != nil {
			return domain.AggregateResult{}, err
		}
	}

	where := []string{"r.dataset_id = ?", "r.collection = ?"}
	args := []any{datasetID, collection}

	if cond, targs, err := s.tenantCond(ctx, datasetID, collection); err != nil {
		return domain.AggregateResult{}, err
	} else if cond != "" {
		where = append(where, cond)
		args = append(args, targs...)
	}

	if spec.Where != nil {
		cond, cargs, err := s.predicateSQL(*spec.Where, col)
		if err != nil {
			return domain.AggregateResult{}, err
		}
		where = append(where, cond)
		args = append(args, cargs...)
	}

	groupCount := len(spec.GroupBy)
	metricCount := len(spec.Metrics)

	innerSelects := make([]string, 0, groupCount+metricCount)
	outerSelects := make([]string, 0, groupCount+metricCount)
	groupCols := make([]string, groupCount)
	groupKinds := make([]aggValKind, groupCount)
	groupColByName := make(map[string]int, groupCount)

	for i, g := range spec.GroupBy {
		ident := s.quoteIdent(fmt.Sprintf("g_%d", i))
		expr, kind := s.groupExprSQL(g, col)
		innerSelects = append(innerSelects, expr+" AS "+ident)
		outerSelects = append(outerSelects, ident)
		groupCols[i] = ident
		groupKinds[i] = kind
		groupColByName[g] = i
	}

	metricCols := make([]string, metricCount)
	metricKinds := make([]aggValKind, metricCount)
	metricColByAlias := make(map[string]int, metricCount)

	for i, m := range spec.Metrics {
		ident := s.quoteIdent(fmt.Sprintf("m_%d", i))
		expr, kind := s.metricExprSQL(m, col)
		innerSelects = append(innerSelects, expr+" AS "+ident)
		outerSelects = append(outerSelects, ident)
		metricCols[i] = ident
		metricKinds[i] = kind
		metricColByAlias[m.Alias] = i
	}

	var sqlText string
	if groupCount == 0 {
		sqlText = "SELECT " + strings.Join(innerSelects, ", ") +
			" FROM fastygo_records r WHERE " + strings.Join(where, " AND ")
	} else {
		groupPositions := make([]string, groupCount)
		for i := range groupPositions {
			groupPositions[i] = fmt.Sprintf("%d", i+1)
		}
		innerSQL := "SELECT " + strings.Join(innerSelects, ", ") +
			" FROM fastygo_records r WHERE " + strings.Join(where, " AND ") +
			" GROUP BY " + strings.Join(groupPositions, ", ")

		orderParts := make([]string, 0, (len(spec.OrderBy)+groupCount)*2)
		orderedGroups := make(map[int]bool, groupCount)
		for _, ob := range spec.OrderBy {
			dir := "ASC"
			if ob.Desc {
				dir = "DESC"
			}
			var colIdent string
			var kind aggValKind
			if idx, ok := groupColByName[ob.Field]; ok {
				colIdent = groupCols[idx]
				kind = groupKinds[idx]
				orderedGroups[idx] = true
			} else {
				idx := metricColByAlias[ob.Field]
				colIdent = metricCols[idx]
				kind = metricKinds[idx]
			}
			orderParts = append(orderParts, s.aggOrderPart(colIdent, kind, dir)...)
		}
		for i := 0; i < groupCount; i++ {
			if orderedGroups[i] {
				continue
			}
			orderParts = append(orderParts, s.aggOrderPart(groupCols[i], groupKinds[i], "ASC")...)
		}

		sqlText = "SELECT " + strings.Join(outerSelects, ", ") +
			" FROM (" + innerSQL + ") AS agg" +
			" ORDER BY " + strings.Join(orderParts, ", ") +
			" LIMIT ?"
		args = append(args, spec.NormalizedLimit())
	}

	rows, err := s.conn(ctx).QueryContext(ctx, s.q(sqlText), args...)
	if err != nil {
		return domain.AggregateResult{}, fmt.Errorf("sqlstore(%s) aggregate: %w", s.dialect.Name(), err)
	}
	defer rows.Close()

	result := domain.AggregateResult{Rows: []domain.AggregateRow{}}
	for rows.Next() {
		dest := make([]any, groupCount+metricCount)
		for i := 0; i < groupCount; i++ {
			dest[i] = newAggScanner(groupKinds[i])
		}
		for i := 0; i < metricCount; i++ {
			dest[groupCount+i] = newAggScanner(metricKinds[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return domain.AggregateResult{}, err
		}
		row := domain.AggregateRow{
			Metrics: make(map[string]any, metricCount),
		}
		if groupCount > 0 {
			row.Group = make(map[string]any, groupCount)
			for i, g := range spec.GroupBy {
				row.Group[g] = readAggScanner(groupKinds[i], dest[i])
			}
		}
		for i, m := range spec.Metrics {
			row.Metrics[m.Alias] = readAggScanner(metricKinds[i], dest[groupCount+i])
		}
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return domain.AggregateResult{}, err
	}
	return result, nil
}

func (s *Store) aggOrderPart(ident string, kind aggValKind, dir string) []string {
	sortIdent := ident
	if kind == aggKindText && s.dialect.Name() == "postgres" {
		sortIdent = ident + " COLLATE \"C\""
	}
	return []string{"(" + ident + " IS NULL) ASC", sortIdent + " " + dir}
}

func (s *Store) groupExprSQL(field string, col *entity.Collection) (string, aggValKind) {
	fieldType := ""
	if col != nil {
		if fd, ok := col.ResolveField(field); ok {
			fieldType = fd.Type
		}
	}
	switch fieldType {
	case "boolean":
		return s.boolIntExpr(field), aggKindBool
	case "integer", "money":
		return s.intExpr(field), aggKindInt
	case "number", "decimal":
		return s.numExpr(field, fieldType), aggKindFloat
	case "":
		return s.scalarCollateExpr(field), aggKindText
	default:
		return s.textCollateExpr(field), aggKindText
	}
}

func (s *Store) metricExprSQL(m domain.AggregateMetric, col *entity.Collection) (string, aggValKind) {
	fieldType := ""
	if col != nil && m.Field != "" && m.Field != "*" {
		if fd, ok := col.ResolveField(m.Field); ok {
			fieldType = fd.Type
		}
	}
	switch m.Op {
	case domain.AggCount:
		if m.Field == "" || m.Field == "*" {
			return "COUNT(*)", aggKindCount
		}
		return "COUNT(" + s.nonNullMarkerSQL(m.Field) + ")", aggKindCount
	case domain.AggSum:
		return "SUM(" + s.numExpr(m.Field, fieldType) + ")", aggKindFloat
	case domain.AggAvg:
		return "AVG(" + s.numExpr(m.Field, fieldType) + ")", aggKindFloat
	case domain.AggMin, domain.AggMax:
		fn := "MIN"
		if m.Op == domain.AggMax {
			fn = "MAX"
		}
		switch {
		case fieldType == "boolean":
			return fn + "(" + s.boolIntExpr(m.Field) + ")", aggKindBool
		case entity.IsNumericType(fieldType):
			return fn + "(" + s.numExpr(m.Field, fieldType) + ")", aggKindFloat
		case fieldType == "":
			return fn + "(" + s.scalarCollateExpr(m.Field) + ")", aggKindText
		default:
			return fn + "(" + s.textCollateExpr(m.Field) + ")", aggKindText
		}
	default:
		return "COUNT(*)", aggKindCount
	}
}

func newAggScanner(kind aggValKind) any {
	switch kind {
	case aggKindCount:
		return new(int64)
	case aggKindInt, aggKindBool:
		return new(sql.NullInt64)
	case aggKindFloat:
		return new(sql.NullFloat64)
	default:
		return new(sql.NullString)
	}
}

func readAggScanner(kind aggValKind, ptr any) any {
	switch kind {
	case aggKindCount:
		return *ptr.(*int64)
	case aggKindInt:
		v := *ptr.(*sql.NullInt64)
		if !v.Valid {
			return nil
		}
		return v.Int64
	case aggKindBool:
		v := *ptr.(*sql.NullInt64)
		if !v.Valid {
			return nil
		}
		return v.Int64 != 0
	case aggKindFloat:
		v := *ptr.(*sql.NullFloat64)
		if !v.Valid {
			return nil
		}
		return v.Float64
	default:
		v := *ptr.(*sql.NullString)
		if !v.Valid {
			return nil
		}
		return v.String
	}
}
