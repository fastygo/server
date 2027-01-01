package domain

import (
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
)

const (
	DefaultPageSize = 100
	MaxPageSize     = 1000
)

// Query selects a page of records ordered by ID.
type Query struct {
	// Filter keeps records whose fields equal every given value.
	Filter map[string]string `json:"filter,omitempty"`
	// Limit caps the page size. Zero uses DefaultPageSize.
	Limit int `json:"limit,omitempty"`
	// Cursor continues after a previous page.
	Cursor string `json:"cursor,omitempty"`
}

// Page is one page of query results.
type Page struct {
	Records    []Record `json:"records"`
	NextCursor string   `json:"nextCursor,omitempty"`
}

// Normalize validates the query and fills in defaults.
func (q Query) Normalize() (Query, error) {
	if q.Limit < 0 || q.Limit > MaxPageSize {
		return q, fmt.Errorf("%w: limit must be between 1 and %d", ErrValidation, MaxPageSize)
	}
	if q.Limit == 0 {
		q.Limit = DefaultPageSize
	}
	if _, err := q.After(); err != nil {
		return q, err
	}
	for f := range q.Filter {
		if strings.TrimSpace(f) == "" {
			return q, fmt.Errorf("%w: empty filter field", ErrValidation)
		}
	}
	return q, nil
}

// After returns the record ID the page starts after.
func (q Query) After() (string, error) {
	if q.Cursor == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(q.Cursor)
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("%w: invalid cursor", ErrValidation)
	}
	return string(raw), nil
}

// FilterFields returns filter fields in a stable order.
func (q Query) FilterFields() []string {
	out := make([]string, 0, len(q.Filter))
	for f := range q.Filter {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// Matches reports whether data satisfies the filter.
func (q Query) Matches(data map[string]any) bool {
	for f, want := range q.Filter {
		if got, ok := IndexValue(data[f]); !ok || got != want {
			return false
		}
	}
	return true
}

// Paginate trims rows fetched with Limit+1 and sets the next cursor.
func (q Query) Paginate(rows []Record) Page {
	if len(rows) <= q.Limit {
		return Page{Records: rows}
	}
	rows = rows[:q.Limit]
	return Page{Records: rows, NextCursor: base64.RawURLEncoding.EncodeToString([]byte(rows[len(rows)-1].ID))}
}

// FieldIndexName is the conventional name of a single-field index used for filters.
func FieldIndexName(field string) string {
	return "field_" + strings.ToLower(field)
}

// FieldIndex declares an index that accelerates filters on field.
func FieldIndex(collection, field string) IndexSpec {
	return IndexSpec{Name: FieldIndexName(field), Collection: collection, Fields: []string{field}}
}

// Eq is one equality filter: Field equals Value.
type Eq struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

// SortField declares one ORDER BY key for ListQuery.
// NULL and missing values always sort last in both ascending and descending order,
// with a stable tie-break by record ID ascending.
type SortField struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc,omitempty"`
}

// ListQuery selects records whose fields match every filter and predicate.
// When OrderBy is empty and Offset is zero, records are ordered by ID with optional Cursor pagination.
// When OrderBy or Offset is set, records are ordered by OrderBy (tie-broken by ID ASC) with Offset/Limit.
// Unlike Query, a zero Limit returns every matching record.
type ListQuery struct {
	// Filters holds plain equality filters on record data fields only.
	Filters []Eq `json:"filters,omitempty"`
	// Predicates holds arbitrary boolean filter trees and comparison predicates.
	Predicates []Filter    `json:"-"`
	OrderBy    []SortField `json:"orderBy,omitempty"`
	Cursor     string      `json:"cursor,omitempty"`
	Offset     int         `json:"offset,omitempty"`
	Limit      int         `json:"limit,omitempty"`
}

// Query converts lq into the equivalent page Query.
// all reports that no limit was requested, so every matching record is returned.
func (lq ListQuery) Query() (q Query, all bool, err error) {
	if lq.Limit < 0 || lq.Limit > MaxPageSize {
		return q, false, fmt.Errorf("%w: limit must be between 1 and %d", ErrValidation, MaxPageSize)
	}
	if lq.Offset < 0 {
		return q, false, fmt.Errorf("%w: offset must be non-negative", ErrValidation)
	}
	if lq.Cursor != "" && (len(lq.OrderBy) > 0 || lq.Offset > 0) {
		return q, false, fmt.Errorf("%w: cursor cannot be combined with orderBy or offset", ErrValidation)
	}
	q = Query{Cursor: lq.Cursor, Limit: lq.Limit}
	if len(lq.Filters) > 0 {
		q.Filter = make(map[string]string, len(lq.Filters))
		for _, f := range lq.Filters {
			if prev, dup := q.Filter[f.Field]; dup && prev != f.Value {
				// Conflicting equalities can never match; keep an impossible value.
				q.Filter[f.Field] = ""
				continue
			}
			q.Filter[f.Field] = f.Value
		}
	}
	if _, err := q.After(); err != nil {
		return q, false, err
	}
	for f := range q.Filter {
		if strings.TrimSpace(f) == "" {
			return q, false, fmt.Errorf("%w: empty filter field", ErrValidation)
		}
	}
	return q, lq.Limit == 0, nil
}
