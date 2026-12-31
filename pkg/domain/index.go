package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Normalization modes for indexed values.
const (
	NormalizeNone  = ""
	NormalizeLower = "lower" // trimmed and lower-cased
	NormalizePath  = "path"  // lower-cased, slash-prefixed path
)

// IndexSpec declares a secondary index over record fields of one collection.
type IndexSpec struct {
	Name       string            `json:"name"`
	Collection string            `json:"collection"`
	Fields     []string          `json:"fields"`
	Normalize  map[string]string `json:"normalize,omitempty"`
	Unique     bool              `json:"unique,omitempty"`
	// Where limits the index to records whose fields equal these values.
	Where map[string]string `json:"where,omitempty"`
}

func (s IndexSpec) Validate() error {
	if !slugRe.MatchString(s.Name) || !slugRe.MatchString(s.Collection) || len(s.Fields) == 0 {
		return fmt.Errorf("%w: invalid index %q", ErrValidation, s.Name)
	}
	for _, f := range s.Fields {
		if strings.TrimSpace(f) == "" {
			return fmt.Errorf("%w: index %q has an empty field", ErrValidation, s.Name)
		}
	}
	for f, mode := range s.Normalize {
		switch mode {
		case NormalizeNone, NormalizeLower, NormalizePath:
		default:
			return fmt.Errorf("%w: unknown normalization %q for %q", ErrValidation, mode, f)
		}
	}
	return nil
}

// IndexValue renders a scalar record value in its canonical index form.
func IndexValue(v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "", false
	case string:
		return x, x != ""
	case bool:
		return strconv.FormatBool(x), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32), true
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number:
		return fmt.Sprint(x), true
	}
	return "", false
}

// NormalizeValue applies a normalization mode.
func NormalizeValue(mode, v string) string {
	switch mode {
	case NormalizeLower:
		return strings.ToLower(strings.TrimSpace(v))
	case NormalizePath:
		return "/" + strings.Trim(strings.ToLower(strings.TrimSpace(v)), "/")
	}
	return v
}

// keyValue renders a scalar key part. Unlike IndexValue, which other callers use
// for tenant checks, guards and filters, an empty string is a present key value.
func keyValue(v any) (string, bool) {
	if str, ok := v.(string); ok {
		return str, true
	}
	return IndexValue(v)
}

// Key returns the index key for data, or false when the record is not indexed.
// A null or missing key part excludes the record; an empty string is indexed.
func (s IndexSpec) Key(data map[string]any) (string, bool) {
	for f, want := range s.Where {
		got, ok := keyValue(data[f])
		if !ok || got != want {
			return "", false
		}
	}
	values := make([]any, len(s.Fields))
	for i, f := range s.Fields {
		values[i] = data[f]
	}
	return s.LookupKey(values...)
}

// LookupKey builds the key for a tuple of values in Fields order.
func (s IndexSpec) LookupKey(values ...any) (string, bool) {
	if len(values) != len(s.Fields) {
		return "", false
	}
	parts := make([]string, len(values))
	for i, v := range values {
		str, ok := keyValue(v)
		if !ok {
			return "", false
		}
		parts[i] = NormalizeValue(s.Normalize[s.Fields[i]], str)
	}
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), true
}

// Equal reports whether two specs describe the same index.
func (s IndexSpec) Equal(o IndexSpec) bool {
	a, _ := json.Marshal(s)
	b, _ := json.Marshal(o)
	return string(a) == string(b)
}
