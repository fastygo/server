package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Filter operators accepted in Filter predicates and ListQuery JSON.
const (
	OpEq       = "eq"
	OpNe       = "ne"
	OpLt       = "lt"
	OpLte      = "lte"
	OpGt       = "gt"
	OpGte      = "gte"
	OpContains = "contains"
	OpIn       = "in"
	OpHasAny   = "hasAny"
	OpRange    = "range"
	OpIsNull   = "isNull"
	OpAnd      = "and"
	OpOr       = "or"
	OpNot      = "not"
)

const maxFilterDepth = MaxFilterDepth

var validFilterFieldRe = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_-]{0,63}$")

// Filter is one predicate node: either a leaf comparison on Field or a boolean
// combinator (OpAnd/OpOr with Children, or OpNot with Child).
// An empty Op means equality, so the historical {"field","value"} shape stays valid.
type Filter struct {
	Op       string   `json:"op,omitempty"`
	Field    string   `json:"field,omitempty"`
	Value    string   `json:"value,omitempty"`
	Values   []string `json:"values,omitempty"`
	From     *string  `json:"from,omitempty"`
	To       *string  `json:"to,omitempty"`
	Children []Filter `json:"children,omitempty"`
	Child    *Filter  `json:"child,omitempty"`
}

func (f Filter) op() string {
	if f.Op == "" {
		return OpEq
	}
	return f.Op
}

// Constructors for Filter predicate trees.
func FilterEq(field, value string) Filter  { return Filter{Op: OpEq, Field: field, Value: value} }
func FilterNe(field, value string) Filter  { return Filter{Op: OpNe, Field: field, Value: value} }
func FilterLt(field, value string) Filter  { return Filter{Op: OpLt, Field: field, Value: value} }
func FilterLte(field, value string) Filter { return Filter{Op: OpLte, Field: field, Value: value} }
func FilterGt(field, value string) Filter  { return Filter{Op: OpGt, Field: field, Value: value} }
func FilterGte(field, value string) Filter { return Filter{Op: OpGte, Field: field, Value: value} }
func FilterIn(field string, values ...string) Filter {
	return Filter{Op: OpIn, Field: field, Values: values}
}
func FilterIsNull(field string) Filter { return Filter{Op: OpIsNull, Field: field} }
func FilterContains(field, value string) Filter {
	return Filter{Op: OpContains, Field: field, Value: value}
}
func FilterHasAny(field string, values ...string) Filter {
	return Filter{Op: OpHasAny, Field: field, Values: values}
}
func FilterRange(field string, from, to *string) Filter {
	return Filter{Op: OpRange, Field: field, From: from, To: to}
}
func FilterAnd(children ...Filter) Filter { return Filter{Op: OpAnd, Children: children} }
func FilterOr(children ...Filter) Filter  { return Filter{Op: OpOr, Children: children} }
func FilterNot(child Filter) Filter       { return Filter{Op: OpNot, Child: &child} }

// Validate checks the recursive structure and operator requirements of f.
func (f Filter) Validate() error {
	return f.validateDepth(0)
}

func (f Filter) validateDepth(depth int) error {
	if depth > maxFilterDepth {
		return fmt.Errorf("%w: filter nesting exceeds %d", ErrValidation, maxFilterDepth)
	}
	switch f.op() {
	case OpAnd, OpOr:
		if strings.TrimSpace(f.Field) != "" {
			return fmt.Errorf("%w: %s predicate must not set field", ErrValidation, f.op())
		}
		if len(f.Children) == 0 {
			return fmt.Errorf("%w: %s requires at least one child predicate", ErrValidation, f.op())
		}
		for _, c := range f.Children {
			if err := c.validateDepth(depth + 1); err != nil {
				return err
			}
		}
		return nil
	case OpNot:
		if strings.TrimSpace(f.Field) != "" {
			return fmt.Errorf("%w: not predicate must not set field", ErrValidation)
		}
		if f.Child == nil {
			return fmt.Errorf("%w: not requires a child predicate", ErrValidation)
		}
		return f.Child.validateDepth(depth + 1)
	}
	if strings.TrimSpace(f.Field) == "" {
		return fmt.Errorf("%w: empty filter field", ErrValidation)
	}
	if !validQueryField(f.Field) {
		return fmt.Errorf("%w: invalid filter field %q", ErrValidation, f.Field)
	}
	switch f.op() {
	case OpEq, OpNe, OpContains, OpIsNull:
		return nil
	case OpLt, OpLte, OpGt, OpGte:
		if f.Value == "" {
			return fmt.Errorf("%w: %s requires a value", ErrValidation, f.op())
		}
		return nil
	case OpIn, OpHasAny:
		if len(f.Values) == 0 {
			return fmt.Errorf("%w: %s requires values", ErrValidation, f.op())
		}
		return nil
	case OpRange:
		if f.From == nil && f.To == nil {
			return fmt.Errorf("%w: range requires from or to", ErrValidation)
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown filter op %q", ErrValidation, f.Op)
	}
}

// Fields returns every unique field referenced anywhere in the predicate tree.
func (f Filter) Fields() []string {
	if f.checkDepth(0) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	var walk func(n Filter)
	walk = func(n Filter) {
		switch n.op() {
		case OpAnd, OpOr:
			for _, c := range n.Children {
				walk(c)
			}
		case OpNot:
			if n.Child != nil {
				walk(*n.Child)
			}
		default:
			if n.Field != "" && !seen[n.Field] {
				seen[n.Field] = true
				out = append(out, n.Field)
			}
		}
	}
	walk(f)
	return out
}

// BoundString renders a JSON string, number, or boolean as a filter bound.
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

// DecodeListQuery parses a ListQuery object, including operator filters, boolean trees, orderBy, and offset.
// ListQuery itself does not implement json.Unmarshaler, so embedding it in MCP arguments keeps sibling fields.
func DecodeListQuery(raw []byte) (ListQuery, error) {
	var lq ListQuery
	var in struct {
		Filters []json.RawMessage `json:"filters"`
		OrderBy []SortField       `json:"orderBy"`
		Cursor  string            `json:"cursor"`
		Offset  int               `json:"offset"`
		Limit   int               `json:"limit"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&in); err != nil {
		return lq, fmt.Errorf("%w: invalid list query: %w", ErrValidation, err)
	}
	lq.OrderBy = in.OrderBy
	lq.Cursor = in.Cursor
	lq.Offset = in.Offset
	lq.Limit = in.Limit
	lq.Filters = nil
	lq.Predicates = nil
	for _, item := range in.Filters {
		f, isEq, err := decodeFilterItem(item)
		if err != nil {
			return lq, err
		}
		if isEq {
			lq.Filters = append(lq.Filters, Eq{Field: f.Field, Value: f.Value})
		} else {
			lq.Predicates = append(lq.Predicates, f)
		}
	}
	return lq, nil
}

func decodeFilterItem(item json.RawMessage) (Filter, bool, error) {
	return decodeFilterItemDepth(item, 0)
}

func decodeFilterItemDepth(item json.RawMessage, depth int) (Filter, bool, error) {
	if depth > MaxFilterDepth {
		return Filter{}, false, filterDepthError()
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(item, &obj); err != nil {
		return Filter{}, false, fmt.Errorf("%w: invalid filter", ErrValidation)
	}
	op := ""
	if rawOp, ok := obj["op"]; ok {
		if err := json.Unmarshal(rawOp, &op); err != nil {
			return Filter{}, false, fmt.Errorf("%w: invalid filter op", ErrValidation)
		}
	}
	var field string
	if rawField, ok := obj["field"]; ok {
		if err := json.Unmarshal(rawField, &field); err != nil {
			return Filter{}, false, fmt.Errorf("%w: invalid filter field", ErrValidation)
		}
	}
	switch op {
	case "", OpEq:
		value := ""
		if rawValue, ok := obj["value"]; ok && string(rawValue) != "null" {
			var v any
			dec := json.NewDecoder(bytes.NewReader(rawValue))
			dec.UseNumber()
			if err := dec.Decode(&v); err != nil {
				return Filter{}, false, fmt.Errorf("%w: invalid filter value", ErrValidation)
			}
			s, err := BoundString(v)
			if err != nil {
				return Filter{}, false, err
			}
			value = s
		}
		return Filter{Op: OpEq, Field: field, Value: value}, true, nil
	case OpNe, OpLt, OpLte, OpGt, OpGte, OpContains:
		value, err := rawBound(obj["value"])
		if err != nil {
			return Filter{}, false, err
		}
		return Filter{Op: op, Field: field, Value: value}, false, nil
	case OpIsNull:
		return Filter{Op: OpIsNull, Field: field}, false, nil
	case OpIn, OpHasAny:
		values, err := rawBounds(obj["values"])
		if err != nil {
			return Filter{}, false, err
		}
		return Filter{Op: op, Field: field, Values: values}, false, nil
	case OpRange:
		f := Filter{Op: OpRange, Field: field}
		if rawFrom, ok := obj["from"]; ok && string(rawFrom) != "null" {
			s, err := rawBound(rawFrom)
			if err != nil {
				return Filter{}, false, err
			}
			f.From = &s
		}
		if rawTo, ok := obj["to"]; ok && string(rawTo) != "null" {
			s, err := rawBound(rawTo)
			if err != nil {
				return Filter{}, false, err
			}
			f.To = &s
		}
		return f, false, nil
	case OpAnd, OpOr:
		var rawChildren []json.RawMessage
		if err := json.Unmarshal(obj["children"], &rawChildren); err != nil {
			return Filter{}, false, fmt.Errorf("%w: %s requires children array", ErrValidation, op)
		}
		children := make([]Filter, 0, len(rawChildren))
		for _, rc := range rawChildren {
			cf, _, err := decodeFilterItemDepth(rc, depth+1)
			if err != nil {
				return Filter{}, false, err
			}
			children = append(children, cf)
		}
		return Filter{Op: op, Children: children}, false, nil
	case OpNot:
		rawChild, ok := obj["child"]
		if !ok || len(rawChild) == 0 || string(rawChild) == "null" {
			return Filter{}, false, fmt.Errorf("%w: not requires child predicate", ErrValidation)
		}
		cf, _, err := decodeFilterItemDepth(rawChild, depth+1)
		if err != nil {
			return Filter{}, false, err
		}
		return Filter{Op: OpNot, Child: &cf}, false, nil
	default:
		return Filter{}, false, fmt.Errorf("%w: unknown filter op %q", ErrValidation, op)
	}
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

// MarshalJSON preserves required empty comparison values, which the default
// encoding would omit and DecodeListQuery would then reject.
func (f Filter) MarshalJSON() ([]byte, error) {
	if err := f.checkEncodedDepth(0); err != nil {
		return nil, err
	}
	type plain Filter
	switch f.Op {
	case OpNe, OpLt, OpLte, OpGt, OpGte, OpContains:
		if f.Value == "" {
			return json.Marshal(struct {
				plain
				Value string `json:"value"`
			}{plain: plain(f), Value: f.Value})
		}
	}
	return json.Marshal(plain(f))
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
		Filters []any       `json:"filters,omitempty"`
		OrderBy []SortField `json:"orderBy,omitempty"`
		Cursor  string      `json:"cursor,omitempty"`
		Offset  int         `json:"offset,omitempty"`
		Limit   int         `json:"limit,omitempty"`
	}{filters, lq.OrderBy, lq.Cursor, lq.Offset, lq.Limit})
}

// ValidateFilters checks predicate shape, orderBy, and offset.
// Field existence against the schema is checked by the service and typed stores.
func (lq ListQuery) ValidateFilters() error {
	if lq.Offset < 0 {
		return fmt.Errorf("%w: offset must be non-negative", ErrValidation)
	}
	if lq.Cursor != "" && (len(lq.OrderBy) > 0 || lq.Offset > 0) {
		return fmt.Errorf("%w: cursor cannot be combined with orderBy or offset", ErrValidation)
	}
	for _, f := range lq.Predicates {
		if err := f.Validate(); err != nil {
			return err
		}
	}
	for _, sf := range lq.OrderBy {
		if strings.TrimSpace(sf.Field) == "" {
			return fmt.Errorf("%w: empty orderBy field", ErrValidation)
		}
		if !validQueryField(sf.Field) {
			return fmt.Errorf("%w: invalid orderBy field %q", ErrValidation, sf.Field)
		}
	}
	return nil
}

// FilterFieldsAll returns every field referenced by equality filters and predicates.
func (lq ListQuery) FilterFieldsAll() []string {
	seen := map[string]bool{}
	var out []string
	add := func(f string) {
		if f != "" && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	for _, f := range lq.Filters {
		add(f.Field)
	}
	for _, f := range lq.Predicates {
		for _, field := range f.Fields() {
			add(field)
		}
	}
	return out
}

// SortFields returns every unique field referenced by OrderBy.
func (lq ListQuery) SortFields() []string {
	seen := map[string]bool{}
	var out []string
	for _, sf := range lq.OrderBy {
		if sf.Field != "" && !seen[sf.Field] {
			seen[sf.Field] = true
			out = append(out, sf.Field)
		}
	}
	return out
}
