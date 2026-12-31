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
		if !matchPredicate(f, data) {
			return false
		}
	}
	return true
}

func matchPredicate(f Filter, data map[string]any) bool {
	v, ok := data[f.Field]
	if !ok || v == nil {
		return false
	}
	switch f.op() {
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
