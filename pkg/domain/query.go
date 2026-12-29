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
