package domain

import (
	"strconv"
	"strings"
)

// MatchesList reports whether data satisfies equality filters and predicates.
func (lq ListQuery) MatchesList(data map[string]any) bool {
	q, _, err := lq.Query()
	if err != nil || !q.Matches(data) {
		return false
	}
	for _, f := range lq.Predicates {
		if !f.Matches(data) {
			return false
		}
	}
	return true
}

// Matches reports whether data satisfies the predicate tree f.
func (f Filter) Matches(data map[string]any) bool {
	if f.checkDepth(0) != nil {
		return false
	}
	return matchPredicate(f, data)
}

func matchPredicate(f Filter, data map[string]any) bool {
	switch f.op() {
	case OpAnd:
		for _, c := range f.Children {
			if !matchPredicate(c, data) {
				return false
			}
		}
		return len(f.Children) > 0
	case OpOr:
		for _, c := range f.Children {
			if matchPredicate(c, data) {
				return true
			}
		}
		return false
	case OpNot:
		if f.Child == nil {
			return false
		}
		return !matchPredicate(*f.Child, data)
	case OpIsNull:
		v, ok := data[f.Field]
		return !ok || v == nil
	}
	v, ok := data[f.Field]
	if !ok || v == nil {
		return false
	}
	switch f.op() {
	case OpEq:
		got, ok := scalarString(v)
		if !ok {
			return false
		}
		return got == f.Value
	case OpNe:
		got, ok := scalarString(v)
		if !ok {
			return false
		}
		return got != f.Value
	case OpLt, OpLte, OpGt, OpGte:
		return matchCompare(f.op(), v, f.Value)
	case OpContains:
		s, ok := v.(string)
		if !ok {
			return false
		}
		return strings.Contains(strings.ToLower(s), strings.ToLower(f.Value))
	case OpIn:
		got, ok := IndexValue(v)
		if !ok {
			return false
		}
		for _, want := range f.Values {
			if want != "" && got == want {
				return true
			}
		}
		return false
	case OpHasAny:
		items, ok := v.([]any)
		if !ok {
			return false
		}
		for _, item := range items {
			got, ok := IndexValue(item)
			if !ok {
				continue
			}
			for _, want := range f.Values {
				if want != "" && got == want {
					return true
				}
			}
		}
		return false
	case OpRange:
		return matchRange(v, f.From, f.To)
	}
	return false
}

func scalarString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 64), true
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	default:
		return "", false
	}
}

func matchCompare(op string, v any, bound string) bool {
	if num, ok := toFloat64(v); ok {
		b, err := strconv.ParseFloat(bound, 64)
		if err != nil {
			return false
		}
		return cmpFloat(op, num, b)
	}
	if s, ok := v.(string); ok {
		// If both string value and bound are numeric (e.g. Entity v3 decimal), compare numerically when bound is numeric?
		// Wait: keep string comparison consistent with SQL textExpr unless field is decimal (handled by typed path).
		return cmpString(op, s, bound)
	}
	return false
}

func toFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	default:
		return 0, false
	}
}

func cmpFloat(op string, a, b float64) bool {
	switch op {
	case OpLt:
		return a < b
	case OpLte:
		return a <= b
	case OpGt:
		return a > b
	case OpGte:
		return a >= b
	}
	return false
}

func cmpString(op string, a, b string) bool {
	switch op {
	case OpLt:
		return a < b
	case OpLte:
		return a <= b
	case OpGt:
		return a > b
	case OpGte:
		return a >= b
	}
	return false
}

func matchRange(v any, from, to *string) bool {
	switch x := v.(type) {
	case float64:
		return numericRange(x, from, to)
	case float32:
		return numericRange(float64(x), from, to)
	case int:
		return numericRange(float64(x), from, to)
	case int64:
		return numericRange(float64(x), from, to)
	case string:
		if from != nil && x < *from {
			return false
		}
		if to != nil && x >= *to {
			return false
		}
		return true
	}
	return false
}

func numericRange(x float64, from, to *string) bool {
	if from != nil {
		n, err := strconv.ParseFloat(*from, 64)
		if err != nil || x < n {
			return false
		}
	}
	if to != nil {
		n, err := strconv.ParseFloat(*to, 64)
		if err != nil || x >= n {
			return false
		}
	}
	return true
}

// LikeContains builds a LIKE pattern that matches value as a literal substring.
func LikeContains(value string) string {
	var b strings.Builder
	b.WriteByte('%')
	for _, r := range strings.ToLower(value) {
		if r == '!' || r == '%' || r == '_' {
			b.WriteByte('!')
		}
		b.WriteRune(r)
	}
	b.WriteByte('%')
	return b.String()
}
