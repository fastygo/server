package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Filter operators accepted in ListQuery JSON.
const (
	OpEq       = "eq"
	OpContains = "contains"
	OpIn       = "in"
	OpHasAny   = "hasAny"
	OpRange    = "range"
)

// Filter is one list predicate. An empty Op means equality, so the historical
// {"field","value"} shape stays valid.
type Filter struct {
	Op     string   `json:"op,omitempty"`
	Field  string   `json:"field"`
	Value  string   `json:"value,omitempty"`
	Values []string `json:"values,omitempty"`
	From   *string  `json:"from,omitempty"`
	To     *string  `json:"to,omitempty"`
}

func (f Filter) op() string {
	if f.Op == "" {
		return OpEq
	}
	return f.Op
}

// BoundString renders a JSON string or number as a filter bound.
func BoundString(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case json.Number:
		return x.String(), nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(x), nil
	default:
		return "", fmt.Errorf("%w: filter value must be a string or number", ErrValidation)
	}
}

// UnmarshalJSON accepts equality objects without op and the operator objects.
// DecodeListQuery parses a ListQuery object, including operator filters.
// ListQuery itself does not implement json.Unmarshaler, so embedding it in MCP arguments keeps sibling fields.
func DecodeListQuery(raw []byte) (ListQuery, error) {
	var lq ListQuery
	var in struct {
		Filters []json.RawMessage `json:"filters"`
		Cursor  string            `json:"cursor"`
		Limit   int               `json:"limit"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&in); err != nil {
		return lq, err
	}
	lq.Cursor = in.Cursor
	lq.Limit = in.Limit
	lq.Filters = nil
	lq.Predicates = nil
	for _, item := range in.Filters {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(item, &obj); err != nil {
			return lq, fmt.Errorf("%w: invalid filter", ErrValidation)
		}
		op := ""
		if rawOp, ok := obj["op"]; ok {
			if err := json.Unmarshal(rawOp, &op); err != nil {
				return lq, fmt.Errorf("%w: invalid filter op", ErrValidation)
			}
		}
		var field string
		if rawField, ok := obj["field"]; ok {
			if err := json.Unmarshal(rawField, &field); err != nil {
				return lq, fmt.Errorf("%w: invalid filter field", ErrValidation)
			}
		}
		switch op {
		case "", OpEq:
			value := ""
			if rawValue, ok := obj["value"]; ok && string(rawValue) != "null" {
				var v any
				if err := json.Unmarshal(rawValue, &v); err != nil {
					return lq, fmt.Errorf("%w: invalid filter value", ErrValidation)
				}
				s, err := BoundString(v)
				if err != nil {
					return lq, err
				}
				value = s
			}
			lq.Filters = append(lq.Filters, Eq{Field: field, Value: value})
		case OpContains:
			value, err := rawBound(obj["value"])
			if err != nil {
				return lq, err
			}
			lq.Predicates = append(lq.Predicates, Filter{Op: OpContains, Field: field, Value: value})
		case OpIn, OpHasAny:
			values, err := rawBounds(obj["values"])
			if err != nil {
				return lq, err
			}
			lq.Predicates = append(lq.Predicates, Filter{Op: op, Field: field, Values: values})
		case OpRange:
			f := Filter{Op: OpRange, Field: field}
			if rawFrom, ok := obj["from"]; ok && string(rawFrom) != "null" {
				s, err := rawBound(rawFrom)
				if err != nil {
					return lq, err
				}
				f.From = &s
			}
			if rawTo, ok := obj["to"]; ok && string(rawTo) != "null" {
				s, err := rawBound(rawTo)
				if err != nil {
					return lq, err
				}
				f.To = &s
			}
			lq.Predicates = append(lq.Predicates, f)
		default:
			return lq, fmt.Errorf("%w: unknown filter op %q", ErrValidation, op)
		}
	}
	return lq, nil
}

func rawBound(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", fmt.Errorf("%w: filter value is required", ErrValidation)
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return "", fmt.Errorf("%w: invalid filter value", ErrValidation)
	}
	return BoundString(v)
}

func rawBounds(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, fmt.Errorf("%w: filter values are required", ErrValidation)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%w: filter values must be an array", ErrValidation)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, err := rawBound(item)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// MarshalJSON writes equality filters in the historical shape and other predicates with op.
func (lq ListQuery) MarshalJSON() ([]byte, error) {
	filters := make([]any, 0, len(lq.Filters)+len(lq.Predicates))
	for _, f := range lq.Filters {
		filters = append(filters, f)
	}
	for _, f := range lq.Predicates {
		filters = append(filters, f)
	}
	return json.Marshal(struct {
		Filters []any  `json:"filters,omitempty"`
		Cursor  string `json:"cursor,omitempty"`
		Limit   int    `json:"limit,omitempty"`
	}{filters, lq.Cursor, lq.Limit})
}

// ValidateFilters checks predicate shape. Field names are checked against the schema by the service.
func (lq ListQuery) ValidateFilters() error {
	for _, f := range lq.Predicates {
		if strings.TrimSpace(f.Field) == "" {
			return fmt.Errorf("%w: empty filter field", ErrValidation)
		}
		switch f.op() {
		case OpContains:
		case OpIn, OpHasAny:
			if len(f.Values) == 0 {
				return fmt.Errorf("%w: %s requires values", ErrValidation, f.op())
			}
		case OpRange:
			if f.From == nil && f.To == nil {
				return fmt.Errorf("%w: range requires from or to", ErrValidation)
			}
		default:
			return fmt.Errorf("%w: unknown filter op %q", ErrValidation, f.Op)
		}
	}
	return nil
}

// FilterFieldsAll returns every field referenced by equality filters and predicates.
func (lq ListQuery) FilterFieldsAll() []string {
	seen := map[string]bool{}
	var out []string
	add := func(f string) {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	for _, f := range lq.Filters {
		add(f.Field)
	}
	for _, f := range lq.Predicates {
		add(f.Field)
	}
	return out
}
