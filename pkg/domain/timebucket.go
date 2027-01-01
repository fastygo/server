package domain

import (
	"fmt"
	"strings"
	"time"
)

// System timestamp columns stored outside record data (fastygo_records.created_at / updated_at).
// In predicates, GroupBy, Groups, and ListQuery.OrderBy these explicit names refer to the system columns.
// Bare createdAt and updatedAt always refer to ordinary record data fields.
const (
	SystemFieldCreatedAt = "$createdAt"
	SystemFieldUpdatedAt = "$updatedAt"
)

// Time bucket units for AggregateGroup. All buckets are computed in UTC.
const (
	BucketDay   = "day"
	BucketWeek  = "week" // ISO week, starts Monday 00:00 UTC
	BucketMonth = "month"
)

// BucketTimeLayout is the canonical RFC3339 UTC layout of bucket start values.
const BucketTimeLayout = "2006-01-02T15:04:05Z"

// IsSystemTimeField reports whether field is exactly $createdAt or $updatedAt.
func IsSystemTimeField(field string) bool {
	return field == SystemFieldCreatedAt || field == SystemFieldUpdatedAt
}

// AggregateGroup is one grouping key of AggregateSpec.Groups.
type AggregateGroup struct {
	// Field is an entity field or a system timestamp column ($createdAt, $updatedAt).
	Field string `json:"field"`
	// Bucket is optional: "day", "week" (ISO, Monday start), or "month". Only valid on system timestamp columns.
	Bucket string `json:"bucket,omitempty"`
	// Alias is the key under which the group value appears in AggregateRow.Group. Empty means Field,
	// including the $ prefix of system columns, so system and data groups have distinct default keys.
	Alias string `json:"alias,omitempty"`
}

// Key returns the AggregateRow.Group key for g.
func (g AggregateGroup) Key() string {
	if g.Alias != "" {
		return g.Alias
	}
	return g.Field
}

// EffectiveGroups returns GroupBy entries (as plain groups) followed by Groups.
func (s AggregateSpec) EffectiveGroups() []AggregateGroup {
	out := make([]AggregateGroup, 0, len(s.GroupBy)+len(s.Groups))
	for _, g := range s.GroupBy {
		out = append(out, AggregateGroup{Field: g})
	}
	return append(out, s.Groups...)
}

// validQueryField accepts an ordinary data field name or one of the explicit system timestamp columns.
func validQueryField(field string) bool {
	return IsSystemTimeField(field) || validFilterFieldRe.MatchString(field)
}

// ParseFilterTime parses an RFC3339 timestamp used as a bound on a system timestamp column.
func ParseFilterTime(v string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(v))
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: invalid timestamp %q (want RFC3339)", ErrValidation, v)
	}
	return t.UTC(), nil
}

// TimeSortKey renders t as a fixed-width, lexicographically chronological UTC key.
func TimeSortKey(t time.Time) string {
	t = t.UTC()
	return t.Format("2006-01-02T15:04:05") + fmt.Sprintf(".%09d", t.Nanosecond())
}

// BucketStart returns the UTC start of the bucket containing t, formatted with BucketTimeLayout.
// An empty bucket returns t formatted as RFC3339Nano in UTC.
func BucketStart(t time.Time, bucket string) string {
	t = t.UTC()
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	switch bucket {
	case BucketDay:
		return day.Format(BucketTimeLayout)
	case BucketWeek:
		off := (int(day.Weekday()) + 6) % 7 // Monday = 0
		return day.AddDate(0, 0, -off).Format(BucketTimeLayout)
	case BucketMonth:
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).Format(BucketTimeLayout)
	default:
		return t.Format(time.RFC3339Nano)
	}
}

// SystemTime returns the system timestamp column of r named field.
func SystemTime(r Record, field string) time.Time {
	if field == SystemFieldUpdatedAt {
		return r.UpdatedAt
	}
	return r.CreatedAt
}

// ValidateSystemTimeFilter checks operator and timestamp bounds of a predicate on a system timestamp column.
func ValidateSystemTimeFilter(f Filter) error {
	op := f.op()
	switch op {
	case OpIsNull:
		return nil
	case OpEq, OpNe, OpLt, OpLte, OpGt, OpGte:
		_, err := ParseFilterTime(f.Value)
		return err
	case OpIn:
		for _, v := range f.Values {
			if _, err := ParseFilterTime(v); err != nil {
				return err
			}
		}
		return nil
	case OpRange:
		if f.From != nil {
			if _, err := ParseFilterTime(*f.From); err != nil {
				return err
			}
		}
		if f.To != nil {
			if _, err := ParseFilterTime(*f.To); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("%w: operator %q is not supported on system timestamp column %q", ErrValidation, op, f.Field)
	}
}

// MatchSystemTimeFilter evaluates a validated predicate leaf on a system timestamp column.
func MatchSystemTimeFilter(f Filter, ts time.Time) bool {
	op := f.op()
	if op == OpIsNull {
		return ts.IsZero()
	}
	if ts.IsZero() {
		return false
	}
	key := TimeSortKey(ts)
	bound := func(v string) (string, bool) {
		t, err := ParseFilterTime(v)
		if err != nil {
			return "", false
		}
		return TimeSortKey(t), true
	}
	switch op {
	case OpEq, OpNe, OpLt, OpLte, OpGt, OpGte:
		b, ok := bound(f.Value)
		if !ok {
			return false
		}
		switch op {
		case OpEq:
			return key == b
		case OpNe:
			return key != b
		case OpLt:
			return key < b
		case OpLte:
			return key <= b
		case OpGt:
			return key > b
		}
		return key >= b
	case OpIn:
		for _, v := range f.Values {
			if b, ok := bound(v); ok && key == b {
				return true
			}
		}
		return false
	case OpRange:
		if f.From != nil {
			if b, ok := bound(*f.From); !ok || key < b {
				return false
			}
		}
		if f.To != nil {
			if b, ok := bound(*f.To); !ok || key >= b {
				return false
			}
		}
		return f.From != nil || f.To != nil
	}
	return false
}
