package sqlstore

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
)

func (s *Store) quoteIdent(name string) string {
	if s.dialect.Name() == "mariadb" {
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func (s *Store) predicateSQL(f domain.Filter, col *entity.Collection) (string, []any, error) {
	op := f.Op
	if op == "" {
		op = domain.OpEq
	}
	switch op {
	case domain.OpAnd, domain.OpOr:
		if len(f.Children) == 0 {
			return "", nil, fmt.Errorf("%w: %s requires children", domain.ErrValidation, op)
		}
		parts := make([]string, 0, len(f.Children))
		var args []any
		for _, c := range f.Children {
			cond, cargs, err := s.predicateSQL(c, col)
			if err != nil {
				return "", nil, err
			}
			parts = append(parts, "("+cond+")")
			args = append(args, cargs...)
		}
		joiner := " AND "
		if op == domain.OpOr {
			joiner = " OR "
		}
		return "(" + strings.Join(parts, joiner) + ")", args, nil
	case domain.OpNot:
		if f.Child == nil {
			return "", nil, fmt.Errorf("%w: not requires a child predicate", domain.ErrValidation)
		}
		cond, cargs, err := s.predicateSQL(*f.Child, col)
		if err != nil {
			return "", nil, err
		}
		if s.dialect.Name() == "postgres" {
			return "(NOT COALESCE((" + cond + "), FALSE))", cargs, nil
		}
		return "(NOT COALESCE((" + cond + "), 0))", cargs, nil
	}
	if domain.IsSystemTimeField(f.Field) {
		return s.systemTimePredicateSQL(f)
	}
	if !jsonField.MatchString(f.Field) {
		return "", nil, fmt.Errorf("%w: invalid filter field %q", domain.ErrValidation, f.Field)
	}
	fieldType := ""
	if col != nil {
		if fd, ok := col.ResolveField(f.Field); ok {
			fieldType = fd.Type
		}
	}
	switch op {
	case domain.OpIsNull:
		return s.isNullSQL(f.Field), nil, nil
	case domain.OpEq:
		return s.scalarExpr(f.Field) + " = ?", []any{f.Value}, nil
	case domain.OpNe:
		return s.scalarExpr(f.Field) + " <> ?", []any{f.Value}, nil
	case domain.OpLt:
		return s.compareSQL(f.Field, fieldType, "<", f.Value)
	case domain.OpLte:
		return s.compareSQL(f.Field, fieldType, "<=", f.Value)
	case domain.OpGt:
		return s.compareSQL(f.Field, fieldType, ">", f.Value)
	case domain.OpGte:
		return s.compareSQL(f.Field, fieldType, ">=", f.Value)
	case domain.OpContains:
		return s.containsSQL(f.Field), []any{domain.LikeContains(f.Value)}, nil
	case domain.OpIn:
		return s.inSQL(f.Field, f.Values)
	case domain.OpHasAny:
		return s.hasAnySQL(f.Field, f.Values)
	case domain.OpRange:
		return s.rangeSQL(f.Field, f.From, f.To)
	default:
		return "", nil, fmt.Errorf("%w: unknown filter op %q", domain.ErrValidation, f.Op)
	}
}

func jsonPath(field string) string {
	return "'$.\"" + field + "\"'"
}

func (s *Store) isNullSQL(field string) string {
	path := jsonPath(field)
	switch s.dialect.Name() {
	case "postgres":
		return "((r.data_json -> '" + field + "') IS NULL OR jsonb_typeof(r.data_json -> '" + field + "') = 'null')"
	case "mariadb":
		return "(JSON_EXTRACT(r.data_json, " + path + ") IS NULL OR JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) = 'NULL')"
	default:
		return "(json_type(r.data_json, " + path + ") IS NULL OR json_type(r.data_json, " + path + ") = 'null')"
	}
}

func (s *Store) nonNullMarkerSQL(field string) string {
	path := jsonPath(field)
	switch s.dialect.Name() {
	case "postgres":
		return "CASE WHEN (r.data_json -> '" + field + "') IS NOT NULL AND jsonb_typeof(r.data_json -> '" + field + "') != 'null' THEN 1 END"
	case "mariadb":
		return "CASE WHEN JSON_EXTRACT(r.data_json, " + path + ") IS NOT NULL AND JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) != 'NULL' THEN 1 END"
	default:
		return "CASE WHEN json_type(r.data_json, " + path + ") IS NOT NULL AND json_type(r.data_json, " + path + ") != 'null' THEN 1 END"
	}
}

func (s *Store) textExpr(field string) string {
	path := jsonPath(field)
	switch s.dialect.Name() {
	case "postgres":
		return "(CASE WHEN jsonb_typeof(r.data_json -> '" + field + "') = 'string' THEN r.data_json ->> '" + field + "' END)"
	case "mariadb":
		return "(CASE WHEN JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) = 'STRING' THEN JSON_UNQUOTE(JSON_EXTRACT(r.data_json, " + path + ")) END)"
	default:
		return "(CASE WHEN json_type(r.data_json, " + path + ") = 'text' THEN json_extract(r.data_json, " + path + ") END)"
	}
}

func (s *Store) textCollateExpr(field string) string {
	path := jsonPath(field)
	switch s.dialect.Name() {
	case "postgres":
		return "(CASE WHEN jsonb_typeof(r.data_json -> '" + field + "') = 'string' THEN (r.data_json ->> '" + field + "') COLLATE \"C\" END)"
	case "mariadb":
		return "(CASE WHEN JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) = 'STRING' THEN BINARY JSON_UNQUOTE(JSON_EXTRACT(r.data_json, " + path + ")) END)"
	default:
		return "(CASE WHEN json_type(r.data_json, " + path + ") = 'text' THEN json_extract(r.data_json, " + path + ") END)"
	}
}

func (s *Store) numExpr(field, fieldType string) string {
	path := jsonPath(field)
	if fieldType == "decimal" {
		switch s.dialect.Name() {
		case "postgres":
			return "(CASE WHEN jsonb_typeof(r.data_json -> '" + field + "') IN ('number', 'string') THEN (r.data_json ->> '" + field + "')::double precision END)"
		case "mariadb":
			return "(CASE WHEN JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) IN ('INTEGER', 'DOUBLE', 'STRING') THEN CAST(JSON_UNQUOTE(JSON_EXTRACT(r.data_json, " + path + ")) AS DOUBLE) END)"
		default:
			return "(CASE WHEN json_type(r.data_json, " + path + ") IN ('integer', 'real', 'text') THEN CAST(json_extract(r.data_json, " + path + ") AS REAL) END)"
		}
	}
	switch s.dialect.Name() {
	case "postgres":
		return "(CASE WHEN jsonb_typeof(r.data_json -> '" + field + "') = 'number' THEN (r.data_json ->> '" + field + "')::double precision END)"
	case "mariadb":
		return "(CASE WHEN JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) IN ('INTEGER', 'DOUBLE') THEN CAST(JSON_UNQUOTE(JSON_EXTRACT(r.data_json, " + path + ")) AS DOUBLE) END)"
	default:
		return "(CASE WHEN json_type(r.data_json, " + path + ") IN ('integer', 'real') THEN CAST(json_extract(r.data_json, " + path + ") AS REAL) END)"
	}
}

func (s *Store) intExpr(field string) string {
	path := jsonPath(field)
	switch s.dialect.Name() {
	case "postgres":
		return "(CASE WHEN jsonb_typeof(r.data_json -> '" + field + "') = 'number' THEN (r.data_json ->> '" + field + "')::bigint END)"
	case "mariadb":
		return "(CASE WHEN JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) IN ('INTEGER', 'DOUBLE') THEN CAST(JSON_UNQUOTE(JSON_EXTRACT(r.data_json, " + path + ")) AS SIGNED) END)"
	default:
		return "(CASE WHEN json_type(r.data_json, " + path + ") IN ('integer', 'real') THEN CAST(json_extract(r.data_json, " + path + ") AS INTEGER) END)"
	}
}

func (s *Store) boolIntExpr(field string) string {
	path := jsonPath(field)
	switch s.dialect.Name() {
	case "postgres":
		return "(CASE WHEN jsonb_typeof(r.data_json -> '" + field + "') = 'boolean' THEN CASE WHEN (r.data_json -> '" + field + "')::boolean THEN 1 ELSE 0 END END)"
	case "mariadb":
		return "(CASE WHEN JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) = 'BOOLEAN' THEN CASE WHEN LOWER(JSON_UNQUOTE(JSON_EXTRACT(r.data_json, " + path + "))) = 'true' THEN 1 ELSE 0 END END)"
	default:
		return "(CASE json_type(r.data_json, " + path + ") WHEN 'true' THEN 1 WHEN 'false' THEN 0 END)"
	}
}

func (s *Store) lowerExpr(expr string) string {
	if s.dialect.Name() == "sqlite" {
		return "fastygo_lower(" + expr + ")"
	}
	return "LOWER(" + expr + ")"
}

func (s *Store) containsSQL(field string) string {
	return s.lowerExpr(s.textExpr(field)) + " LIKE ? ESCAPE '!'"
}

func (s *Store) scalarExpr(field string) string {
	path := jsonPath(field)
	switch s.dialect.Name() {
	case "postgres":
		return "(CASE WHEN jsonb_typeof(r.data_json -> '" + field + "') IN ('string', 'number', 'boolean') THEN r.data_json ->> '" + field + "' END)"
	case "mariadb":
		return "(CASE WHEN JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) IN ('STRING', 'INTEGER', 'DOUBLE', 'BOOLEAN') THEN BINARY JSON_UNQUOTE(JSON_EXTRACT(r.data_json, " + path + ")) END)"
	default:
		return "(CASE json_type(r.data_json, " + path + ") WHEN 'true' THEN 'true' WHEN 'false' THEN 'false' WHEN 'text' THEN json_extract(r.data_json, " + path + ") WHEN 'integer' THEN CAST(json_extract(r.data_json, " + path + ") AS TEXT) WHEN 'real' THEN CAST(json_extract(r.data_json, " + path + ") AS TEXT) END)"
	}
}

func (s *Store) scalarCollateExpr(field string) string {
	if s.dialect.Name() == "postgres" {
		return "(" + s.scalarExpr(field) + " COLLATE \"C\")"
	}
	return s.scalarExpr(field)
}

func (s *Store) boundCastSQL() string {
	switch s.dialect.Name() {
	case "postgres":
		return "CAST(? AS DOUBLE PRECISION)"
	case "mariadb":
		return "CAST(? AS DOUBLE)"
	default:
		return "CAST(? AS REAL)"
	}
}

func (s *Store) compareSQL(field, fieldType, op, value string) (string, []any, error) {
	if entity.IsNumericType(fieldType) {
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return "1 = 0", nil, nil
		}
		num := s.numExpr(field, fieldType)
		return "(" + num + " IS NOT NULL AND " + num + " " + op + " " + s.boundCastSQL() + ")", []any{value}, nil
	}
	if fieldType != "" {
		text := s.textCollateExpr(field)
		if s.dialect.Name() == "postgres" {
			return "(" + text + " IS NOT NULL AND " + text + " " + op + " (? COLLATE \"C\"))", []any{value}, nil
		}
		return "(" + text + " IS NOT NULL AND " + text + " " + op + " ?)", []any{value}, nil
	}
	text := s.textCollateExpr(field)
	textCond := "(" + text + " IS NOT NULL AND " + text + " " + op + " ?)"
	if s.dialect.Name() == "postgres" {
		textCond = "(" + text + " IS NOT NULL AND " + text + " " + op + " (? COLLATE \"C\"))"
	}
	if _, err := strconv.ParseFloat(value, 64); err != nil {
		return textCond, []any{value}, nil
	}
	num := s.numExpr(field, "")
	numCond := "(" + num + " IS NOT NULL AND " + num + " " + op + " " + s.boundCastSQL() + ")"
	return "(" + numCond + " OR " + textCond + ")", []any{value, value}, nil
}

func usable(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func marks(n int) string {
	return strings.TrimRight(strings.Repeat("?,", n), ",")
}

func (s *Store) inSQL(field string, values []string) (string, []any, error) {
	vals := usable(values)
	if len(vals) == 0 {
		return "1 = 0", nil, nil
	}
	args := make([]any, len(vals))
	for i, v := range vals {
		args[i] = v
	}
	return s.scalarExpr(field) + " IN (" + marks(len(vals)) + ")", args, nil
}

func (s *Store) hasAnySQL(field string, values []string) (string, []any, error) {
	vals := usable(values)
	if len(vals) == 0 {
		return "1 = 0", nil, nil
	}
	args := make([]any, len(vals))
	for i, v := range vals {
		args[i] = v
	}
	path := jsonPath(field)
	m := marks(len(vals))
	switch s.dialect.Name() {
	case "postgres":
		return "EXISTS (SELECT 1 FROM jsonb_array_elements_text(CASE WHEN jsonb_typeof(r.data_json -> '" + field + "') = 'array' THEN r.data_json -> '" + field + "' ELSE '[]'::jsonb END) AS e(v) WHERE e.v IN (" + m + "))", args, nil
	case "mariadb":
		return "EXISTS (SELECT 1 FROM JSON_TABLE(CASE WHEN JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) = 'ARRAY' THEN JSON_EXTRACT(r.data_json, " + path + ") ELSE JSON_ARRAY() END, '$[*]' COLUMNS (v TEXT PATH '$')) AS jt WHERE BINARY jt.v IN (" + m + "))", args, nil
	default:
		return "EXISTS (SELECT 1 FROM json_each(CASE WHEN json_type(r.data_json, " + path + ") = 'array' THEN json_extract(r.data_json, " + path + ") ELSE '[]' END) WHERE json_each.value IN (" + m + "))", args, nil
	}
}

func (s *Store) rangeSQL(field string, from, to *string) (string, []any, error) {
	path := jsonPath(field)
	var num, text string
	switch s.dialect.Name() {
	case "postgres":
		num = "(CASE WHEN jsonb_typeof(r.data_json -> '" + field + "') = 'number' THEN (r.data_json ->> '" + field + "')::numeric END)"
		text = "(CASE WHEN jsonb_typeof(r.data_json -> '" + field + "') = 'string' THEN r.data_json ->> '" + field + "' END)"
	case "mariadb":
		num = "(CASE WHEN JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) IN ('INTEGER', 'DOUBLE') THEN CAST(JSON_UNQUOTE(JSON_EXTRACT(r.data_json, " + path + ")) AS DECIMAL(38, 10)) END)"
		text = "(CASE WHEN JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) = 'STRING' THEN BINARY JSON_UNQUOTE(JSON_EXTRACT(r.data_json, " + path + ")) END)"
	default:
		num = "(CASE WHEN json_type(r.data_json, " + path + ") IN ('integer', 'real') THEN json_extract(r.data_json, " + path + ") END)"
		text = "(CASE WHEN json_type(r.data_json, " + path + ") = 'text' THEN json_extract(r.data_json, " + path + ") END)"
	}
	boundCast := "CAST(? AS REAL)"
	switch s.dialect.Name() {
	case "postgres":
		boundCast = "CAST(? AS NUMERIC)"
	case "mariadb":
		boundCast = "CAST(? AS DECIMAL(38, 10))"
	}
	numParts := []string{num + " IS NOT NULL"}
	textParts := []string{text + " IS NOT NULL"}
	var numArgs, textArgs []any
	if from != nil {
		numParts = append(numParts, num+" >= "+boundCast)
		numArgs = append(numArgs, *from)
		textParts = append(textParts, text+" >= ?")
		textArgs = append(textArgs, *from)
	}
	if to != nil {
		numParts = append(numParts, num+" < "+boundCast)
		numArgs = append(numArgs, *to)
		textParts = append(textParts, text+" < ?")
		textArgs = append(textArgs, *to)
	}
	numeric := true
	for _, bound := range []*string{from, to} {
		if bound == nil {
			continue
		}
		if _, err := strconv.ParseFloat(*bound, 64); err != nil {
			numeric = false
		}
	}
	textSQL := "(" + strings.Join(textParts, " AND ") + ")"
	if !numeric {
		return textSQL, textArgs, nil
	}
	return "((" + strings.Join(numParts, " AND ") + ") OR " + textSQL + ")", append(numArgs, textArgs...), nil
}
