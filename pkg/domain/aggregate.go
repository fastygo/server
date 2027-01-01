package domain

import (
	"fmt"
	"strings"
)

// Aggregate metric operations.
const (
	AggCount = "count"
	AggSum   = "sum"
	AggAvg   = "avg"
	AggMin   = "min"
	AggMax   = "max"
)

const (
	DefaultAggregateGroupLimit = 1000
	MaxAggregateGroupLimit     = 10000
)

// AggregateMetric declares one aggregate computation.
type AggregateMetric struct {
	// Alias is the key under which the computed value appears in AggregateRow.Metrics.
	Alias string `json:"alias"`
	// Op is one of AggCount, AggSum, AggAvg, AggMin, AggMax.
	Op string `json:"op"`
	// Field is the entity field to aggregate. Empty or "*" is allowed only for AggCount (COUNT(*)).
	Field string `json:"field,omitempty"`
}

// AggregateSort orders grouped aggregate rows by a group field or metric alias.
type AggregateSort struct {
	// Field must match either a group key (a GroupBy field or a Groups alias/field) or an Alias in Metrics.
	Field string `json:"field"`
	Desc  bool   `json:"desc,omitempty"`
}

// AggregateSpec describes a SQL-pushed aggregation query over a collection.
type AggregateSpec struct {
	// Where is an optional arbitrary boolean filter predicate pushed to SQL WHERE.
	Where *Filter `json:"where,omitempty"`
	// GroupBy lists 0..n entity fields (or system timestamp columns createdAt/updatedAt) to group by.
	GroupBy []string `json:"groupBy,omitempty"`
	// Groups lists additional grouping keys evaluated after GroupBy. A group may carry a time
	// Bucket (day, week, month; UTC) on a system timestamp column and an Alias used as the
	// key in AggregateRow.Group and in OrderBy.
	Groups []AggregateGroup `json:"groups,omitempty"`
	// Metrics lists 1..n aggregate metrics to compute.
	Metrics []AggregateMetric `json:"metrics"`
	// OrderBy optionally orders grouped rows by group fields or metric aliases.
	// NULL values sort last; remaining GroupBy fields act as deterministic ASC tie-breakers.
	OrderBy []AggregateSort `json:"orderBy,omitempty"`
	// Limit caps the number of returned groups when the query is grouped.
	// Zero uses DefaultAggregateGroupLimit; must not exceed MaxAggregateGroupLimit.
	Limit int `json:"limit,omitempty"`
}

// AggregateRow is one aggregated group (or the single ungrouped result row).
type AggregateRow struct {
	Group   map[string]any `json:"group,omitempty"`
	Metrics map[string]any `json:"metrics"`
}

// AggregateResult is the output of RecordAggregator.Aggregate.
type AggregateResult struct {
	Rows []AggregateRow `json:"rows"`
}

// NormalizedLimit returns the effective group limit for grouped queries.
func (s AggregateSpec) NormalizedLimit() int {
	if s.Limit <= 0 {
		return DefaultAggregateGroupLimit
	}
	return s.Limit
}

// Validate checks structural validity of AggregateSpec.
// Field existence and type compatibility are checked against the Entity v3 model.
func (s AggregateSpec) Validate() error {
	if len(s.Metrics) == 0 {
		return fmt.Errorf("%w: aggregate requires at least one metric", ErrValidation)
	}
	if s.Limit < 0 || s.Limit > MaxAggregateGroupLimit {
		return fmt.Errorf("%w: aggregate limit must be between 1 and %d", ErrValidation, MaxAggregateGroupLimit)
	}
	if s.Where != nil {
		if err := s.Where.Validate(); err != nil {
			return err
		}
	}
	groupSet := make(map[string]bool, len(s.GroupBy)+len(s.Groups))
	for _, g := range s.GroupBy {
		if strings.TrimSpace(g) == "" || !validFilterFieldRe.MatchString(g) {
			return fmt.Errorf("%w: invalid groupBy field %q", ErrValidation, g)
		}
		if groupSet[g] {
			return fmt.Errorf("%w: duplicate groupBy field %q", ErrValidation, g)
		}
		groupSet[g] = true
	}
	for _, g := range s.Groups {
		if strings.TrimSpace(g.Field) == "" || !validFilterFieldRe.MatchString(g.Field) {
			return fmt.Errorf("%w: invalid group field %q", ErrValidation, g.Field)
		}
		if g.Alias != "" && !validFilterFieldRe.MatchString(g.Alias) {
			return fmt.Errorf("%w: invalid group alias %q", ErrValidation, g.Alias)
		}
		switch g.Bucket {
		case "":
		case BucketDay, BucketWeek, BucketMonth:
			if !IsSystemTimeField(g.Field) {
				return fmt.Errorf("%w: bucket %q requires a system timestamp column (createdAt or updatedAt), got %q", ErrValidation, g.Bucket, g.Field)
			}
		default:
			return fmt.Errorf("%w: unknown bucket %q", ErrValidation, g.Bucket)
		}
		key := g.Key()
		if groupSet[key] {
			return fmt.Errorf("%w: duplicate group key %q", ErrValidation, key)
		}
		groupSet[key] = true
	}
	metricAliases := make(map[string]bool, len(s.Metrics))
	for _, m := range s.Metrics {
		if strings.TrimSpace(m.Alias) == "" || !validFilterFieldRe.MatchString(m.Alias) {
			return fmt.Errorf("%w: invalid metric alias %q", ErrValidation, m.Alias)
		}
		if metricAliases[m.Alias] {
			return fmt.Errorf("%w: duplicate metric alias %q", ErrValidation, m.Alias)
		}
		metricAliases[m.Alias] = true
		switch m.Op {
		case AggCount:
			if m.Field != "" && m.Field != "*" && !validFilterFieldRe.MatchString(m.Field) {
				return fmt.Errorf("%w: invalid metric field %q", ErrValidation, m.Field)
			}
		case AggSum, AggAvg, AggMin, AggMax:
			if strings.TrimSpace(m.Field) == "" || m.Field == "*" || !validFilterFieldRe.MatchString(m.Field) {
				return fmt.Errorf("%w: metric %s requires a valid field", ErrValidation, m.Op)
			}
		default:
			return fmt.Errorf("%w: unknown aggregate metric op %q", ErrValidation, m.Op)
		}
	}
	if len(s.OrderBy) > 0 && len(s.GroupBy) == 0 && len(s.Groups) == 0 {
		return fmt.Errorf("%w: orderBy requires groupBy", ErrValidation)
	}
	for _, ob := range s.OrderBy {
		if strings.TrimSpace(ob.Field) == "" {
			return fmt.Errorf("%w: empty aggregate orderBy field", ErrValidation)
		}
		if !groupSet[ob.Field] && !metricAliases[ob.Field] {
			return fmt.Errorf("%w: aggregate orderBy %q must reference a groupBy field or metric alias", ErrValidation, ob.Field)
		}
	}
	return nil
}

// ReferencedFields returns every unique entity field referenced by Where, GroupBy, and Metrics.
func (s AggregateSpec) ReferencedFields() []string {
	seen := map[string]bool{}
	var out []string
	add := func(f string) {
		if f != "" && f != "*" && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	if s.Where != nil {
		for _, f := range s.Where.Fields() {
			add(f)
		}
	}
	for _, g := range s.GroupBy {
		add(g)
	}
	for _, g := range s.Groups {
		add(g.Field)
	}
	for _, m := range s.Metrics {
		add(m.Field)
	}
	return out
}
