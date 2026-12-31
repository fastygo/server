package sqlstore

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/fastygo/server/pkg/domain"
)

func (s *Store) predicateSQL(f domain.Filter) (string, []any, error) {
	switch f.Op {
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
