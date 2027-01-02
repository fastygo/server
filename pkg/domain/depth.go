package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"time"
)

const (
	// MaxNestingDepth is the maximum number of nested arrays and objects in JSON,
	// record data, and MCP parameters. It matches encoding/json.
	MaxNestingDepth = 10000
	// MaxFilterDepth is the maximum depth of a Filter tree. The root has depth 0.
	MaxFilterDepth = 32
)

func nestingError() error {
	return fmt.Errorf("%w: nesting exceeds %d", ErrValidation, MaxNestingDepth)
}

func filterDepthError() error {
	return fmt.Errorf("%w: filter nesting exceeds %d", ErrValidation, MaxFilterDepth)
}

// CheckDataDepth rejects deeply nested or cyclic data without restricting
// the types of values that legacy records may contain.
func CheckDataDepth(v any) error {
	return checkDataDepth(v, 0)
}

func checkDataDepth(v any, depth int) error {
	switch x := v.(type) {
	case nil, string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64, json.Number, time.Time,
		[]string, []byte, json.RawMessage:
		return nil
	case map[string]any:
		if depth >= MaxNestingDepth {
			return nestingError()
		}
		for _, item := range x {
			if err := checkDataDepth(item, depth+1); err != nil {
				return err
			}
		}
		return nil
	case []any:
		if depth >= MaxNestingDepth {
			return nestingError()
		}
		for _, item := range x {
			if err := checkDataDepth(item, depth+1); err != nil {
				return err
			}
		}
		return nil
	default:
		return checkReflectDepth(reflect.ValueOf(v), depth, depth)
	}
}

var timeType = reflect.TypeOf(time.Time{})

func checkReflectDepth(v reflect.Value, depth, steps int) error {
	if !v.IsValid() {
		return nil
	}
	if steps > 2*MaxNestingDepth {
		return nestingError()
	}
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		return checkReflectDepth(v.Elem(), depth, steps+1)
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 || v.Len() == 0 {
			return nil
		}
		if depth >= MaxNestingDepth {
			return nestingError()
		}
		for i := 0; i < v.Len(); i++ {
			if err := checkReflectDepth(v.Index(i), depth+1, steps+1); err != nil {
				return err
			}
		}
	case reflect.Map:
		if v.IsNil() {
			return nil
		}
		if depth >= MaxNestingDepth {
			return nestingError()
		}
		iter := v.MapRange()
		for iter.Next() {
			if err := checkReflectDepth(iter.Key(), depth+1, steps+1); err != nil {
				return err
			}
			if err := checkReflectDepth(iter.Value(), depth+1, steps+1); err != nil {
				return err
			}
		}
	case reflect.Struct:
		if v.Type() == timeType {
			return nil
		}
		for i := 0; i < v.NumField(); i++ {
			if err := checkReflectDepth(v.Field(i), depth, steps+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// CheckJSONDepth iteratively rejects raw JSON whose arrays and objects are nested
// deeper than MaxNestingDepth. It does not otherwise validate JSON syntax.
func CheckJSONDepth(raw []byte) error {
	depth := 0
	inString := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			switch c {
			case '\\':
				i++
			case '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '[', '{':
			depth++
			if depth > MaxNestingDepth {
				return nestingError()
			}
		case ']', '}':
			if depth > 0 {
				depth--
			}
		}
	}
	return nil
}

// checkDepth checks the branches that filter evaluation traverses.
func (f Filter) checkDepth(depth int) error {
	if depth > MaxFilterDepth {
		return filterDepthError()
	}
	switch f.op() {
	case OpAnd, OpOr:
		for _, c := range f.Children {
			if err := c.checkDepth(depth + 1); err != nil {
				return err
			}
		}
	case OpNot:
		if f.Child != nil {
			return f.Child.checkDepth(depth + 1)
		}
	}
	return nil
}

// checkEncodedDepth checks every branch that JSON encoding includes.
func (f Filter) checkEncodedDepth(depth int) error {
	if depth > MaxFilterDepth {
		return filterDepthError()
	}
	for _, c := range f.Children {
		if err := c.checkEncodedDepth(depth + 1); err != nil {
			return err
		}
	}
	if f.Child != nil {
		return f.Child.checkEncodedDepth(depth + 1)
	}
	return nil
}

// filterValue mirrors Filter without custom JSON methods, so one decode reads
// the whole tree.
type filterValue struct {
	Op       string        `json:"op,omitempty"`
	Field    string        `json:"field,omitempty"`
	Value    string        `json:"value,omitempty"`
	Values   []string      `json:"values,omitempty"`
	From     *string       `json:"from,omitempty"`
	To       *string       `json:"to,omitempty"`
	Children []filterValue `json:"children,omitempty"`
	Child    *filterValue  `json:"child,omitempty"`
}

func (f Filter) wire() filterValue {
	v := filterValue{Op: f.Op, Field: f.Field, Value: f.Value, Values: f.Values, From: f.From, To: f.To}
	if f.Children != nil {
		v.Children = make([]filterValue, len(f.Children))
		for i, c := range f.Children {
			v.Children[i] = c.wire()
		}
	}
	if f.Child != nil {
		c := f.Child.wire()
		v.Child = &c
	}
	return v
}

func (v filterValue) filter(depth int) (Filter, error) {
	if depth > MaxFilterDepth {
		return Filter{}, filterDepthError()
	}
	f := Filter{Op: v.Op, Field: v.Field, Value: v.Value, Values: v.Values, From: v.From, To: v.To}
	if v.Children != nil {
		f.Children = make([]Filter, len(v.Children))
		for i, c := range v.Children {
			var err error
			f.Children[i], err = c.filter(depth + 1)
			if err != nil {
				return Filter{}, err
			}
		}
	}
	if v.Child != nil {
		c, err := v.Child.filter(depth + 1)
		if err != nil {
			return Filter{}, err
		}
		f.Child = &c
	}
	return f, nil
}

// UnmarshalJSON decodes a filter and rejects trees deeper than MaxFilterDepth.
func (f *Filter) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	if err := f.checkEncodedDepth(0); err != nil {
		return err
	}
	v := f.wire()
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	out, err := v.filter(0)
	if err != nil {
		return err
	}
	*f = out
	return nil
}
