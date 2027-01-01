package sqlstore

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

var _ ports.QueryStore = (*Store)(nil)

var jsonField = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

func (s *Store) QueryRecords(ctx context.Context, datasetID, collection string, q domain.Query) (_ domain.Page, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	q, err := q.Normalize()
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
				// Preserve query filter semantics, where empty filtered values do not match.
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
	if cond, targs, err := s.tenantCond(ctx, datasetID, collection); err != nil {
		return domain.Page{}, err
	} else if cond != "" {
		where = append(where, cond)
		args = append(args, targs...)
	}
	args = append(args, q.Limit+1)
	rows, err := s.queryRecords(ctx, "SELECT "+recordCols+" FROM fastygo_records r WHERE "+strings.Join(where, " AND ")+
		" ORDER BY "+idCol+" ASC LIMIT ?", args...)
	if err != nil {
		return domain.Page{}, err
	}
	return q.Paginate(rows), nil
}

func plainIndex(specs []domain.IndexSpec, field string) (domain.IndexSpec, bool) {
	for _, s := range specs {
		if len(s.Fields) == 1 && s.Fields[0] == field && len(s.Where) == 0 && s.Normalize[field] == domain.NormalizeNone {
			return s, true
		}
	}
	return domain.IndexSpec{}, false
}

// binary forces byte-wise ordering so cursors behave the same on every driver.
func (s *Store) binary(expr string) string {
	switch s.dialect.Name() {
	case "postgres":
		return expr + ` COLLATE "C"`
	}
	return expr
}

func (s *Store) jsonEquals(field, want string) (string, []any) {
	if want == "" {
		return "1 = 0", nil
	}
	path := `'$."` + field + `"'`
	switch s.dialect.Name() {
	case "postgres":
		return `(jsonb_typeof(r.data_json -> '` + field + `') IN ('string', 'number', 'boolean') AND r.data_json ->> '` + field + `' = ?)`, []any{want}
	case "mariadb":
		return "(JSON_TYPE(JSON_EXTRACT(r.data_json, " + path + ")) IN ('STRING', 'INTEGER', 'DOUBLE', 'BOOLEAN') AND BINARY JSON_UNQUOTE(JSON_EXTRACT(r.data_json, " + path + ")) = ?)", []any{want}
	}
	return `(CASE json_type(r.data_json, ` + path + `)
		WHEN 'true' THEN 'true' WHEN 'false' THEN 'false'
		WHEN 'text' THEN json_extract(r.data_json, ` + path + `)
		WHEN 'integer' THEN CAST(json_extract(r.data_json, ` + path + `) AS TEXT)
		WHEN 'real' THEN CAST(json_extract(r.data_json, ` + path + `) AS TEXT)
		END) = ?`, []any{want}
}
