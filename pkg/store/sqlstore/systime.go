package sqlstore

import (
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

// systemTimeCol returns the SQL column for a system timestamp field.
func systemTimeCol(field string) string {
	if field == domain.SystemFieldUpdatedAt {
		return "r.updated_at"
	}
	return "r.created_at"
}

// systemTimeKeySQL returns a fixed-width UTC key (YYYY-MM-DDTHH:MM:SS.nnnnnnnnn) that sorts
// chronologically as text. Stored values are UTC RFC3339Nano strings, where the fraction is
// optional and trailing zeros are omitted, so raw text order is not chronological.
func (s *Store) systemTimeKeySQL(field string) string {
	c := systemTimeCol(field)
	var frac string
	switch s.dialect.Name() {
	case "postgres":
		frac = "CASE WHEN substr(" + c + ", 20, 1) = '.' THEN rpad(split_part(substr(" + c + ", 21), 'Z', 1), 9, '0') ELSE '000000000' END"
	case "mariadb":
		frac = "CASE WHEN substr(" + c + ", 20, 1) = '.' THEN rpad(substring_index(substr(" + c + ", 21), 'Z', 1), 9, '0') ELSE '000000000' END"
	default:
		frac = "CASE WHEN substr(" + c + ", 20, 1) = '.' THEN substr(substr(" + c + ", 21, instr(substr(" + c + ", 21), 'Z') - 1) || '000000000', 1, 9) ELSE '000000000' END"
	}
	if s.dialect.Name() == "mariadb" {
		return "CONCAT(substr(" + c + ", 1, 19), '.', " + frac + ")"
	}
	return "(substr(" + c + ", 1, 19) || '.' || " + frac + ")"
}

// systemTimeBucketSQL returns the canonical RFC3339 UTC bucket start of a system timestamp column.
// An empty bucket returns the stored timestamp normalized to UTC RFC3339Nano.
func (s *Store) systemTimeBucketSQL(field, bucket string) string {
	c := systemTimeCol(field)
	switch s.dialect.Name() {
	case "postgres":
		switch bucket {
		case domain.BucketDay, domain.BucketWeek, domain.BucketMonth:
			return "to_char(date_trunc('" + bucket + "', substr(" + c + ", 1, 19)::timestamp), 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"')"
		default:
			return "(" + c + ")"
		}
	case "mariadb":
		d := "CAST(substr(" + c + ", 1, 10) AS DATE)"
		switch bucket {
		case domain.BucketDay:
			return "CONCAT(substr(" + c + ", 1, 10), 'T00:00:00Z')"
		case domain.BucketWeek:
			return "CONCAT(DATE_FORMAT(DATE_SUB(" + d + ", INTERVAL WEEKDAY(" + d + ") DAY), '%Y-%m-%d'), 'T00:00:00Z')"
		case domain.BucketMonth:
			return "CONCAT(substr(" + c + ", 1, 7), '-01T00:00:00Z')"
		default:
			return "(" + c + ")"
		}
	default:
		switch bucket {
		case domain.BucketDay:
			return "(substr(" + c + ", 1, 10) || 'T00:00:00Z')"
		case domain.BucketWeek:
			return "(date(substr(" + c + ", 1, 10), '-' || ((CAST(strftime('%w', substr(" + c + ", 1, 10)) AS INTEGER) + 6) % 7) || ' days') || 'T00:00:00Z')"
		case domain.BucketMonth:
			return "(substr(" + c + ", 1, 7) || '-01T00:00:00Z')"
		default:
			return "(" + c + ")"
		}
	}
}

func timeKeyBound(v string) (string, error) {
	t, err := domain.ParseFilterTime(v)
	if err != nil {
		return "", err
	}
	return domain.TimeSortKey(t), nil
}

// systemTimePredicateSQL compiles a predicate leaf on a system timestamp column.
func (s *Store) systemTimePredicateSQL(f domain.Filter) (string, []any, error) {
	if err := domain.ValidateSystemTimeFilter(f); err != nil {
		return "", nil, err
	}
	op := f.Op
	if op == "" {
		op = domain.OpEq
	}
	key := s.systemTimeKeySQL(f.Field)
	switch op {
	case domain.OpIsNull:
		// System timestamp columns are NOT NULL.
		return "1 = 0", nil, nil
	case domain.OpEq, domain.OpNe, domain.OpLt, domain.OpLte, domain.OpGt, domain.OpGte:
		b, err := timeKeyBound(f.Value)
		if err != nil {
			return "", nil, err
		}
		sqlOp := map[string]string{domain.OpEq: "=", domain.OpNe: "<>", domain.OpLt: "<", domain.OpLte: "<=", domain.OpGt: ">", domain.OpGte: ">="}[op]
		return "(" + key + " " + sqlOp + " ?)", []any{b}, nil
	case domain.OpIn:
		if len(f.Values) == 0 {
			return "1 = 0", nil, nil
		}
		args := make([]any, 0, len(f.Values))
		marks := ""
		for i, v := range f.Values {
			b, err := timeKeyBound(v)
			if err != nil {
				return "", nil, err
			}
			if i > 0 {
				marks += ", "
			}
			marks += "?"
			args = append(args, b)
		}
		return "(" + key + " IN (" + marks + "))", args, nil
	case domain.OpRange:
		cond := "1 = 1"
		var args []any
		if f.From != nil {
			b, err := timeKeyBound(*f.From)
			if err != nil {
				return "", nil, err
			}
			cond += " AND " + key + " >= ?"
			args = append(args, b)
		}
		if f.To != nil {
			b, err := timeKeyBound(*f.To)
			if err != nil {
				return "", nil, err
			}
			cond += " AND " + key + " < ?"
			args = append(args, b)
		}
		return "(" + cond + ")", args, nil
	}
	return "", nil, fmt.Errorf("%w: operator %q is not supported on system timestamp column %q", domain.ErrValidation, op, f.Field)
}
