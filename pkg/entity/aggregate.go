package entity

import (
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

// ResolveField looks up a field by its canonical Name or its belongsTo ForeignKey.
func (c Collection) ResolveField(name string) (Field, bool) {
	for _, f := range c.Fields {
		if f.Name == name || (f.ForeignKey != "" && f.ForeignKey == name) {
			return f, true
		}
	}
	return Field{}, false
}

// IsNumericType reports whether an Entity v3 field type supports numeric arithmetic (sum, avg).
func IsNumericType(typ string) bool {
	switch typ {
	case "integer", "number", "money", "decimal":
		return true
	default:
		return false
	}
}

// IsGroupableType reports whether an Entity v3 field type can be used in GROUP BY or ORDER BY.
func IsGroupableType(typ string) bool {
	switch typ {
	case "json", "manyToMany":
		return false
	default:
		return validFieldTypes[typ]
	}
}

// IsOrderedScalarType reports whether an Entity v3 field type supports <, <=, >, >=, range, min, max.
func IsOrderedScalarType(typ string) bool {
	switch typ {
	case "json", "manyToMany":
		return false
	default:
		return validFieldTypes[typ]
	}
}

// ValidateFilter checks every field and operator in f against the Entity v3 collection schema.
func (c Collection) ValidateFilter(f domain.Filter) error {
	if err := f.Validate(); err != nil {
		return err
	}
	return c.validateFilterNode(f)
}

func (c Collection) validateFilterNode(f domain.Filter) error {
	return c.validateFilterNodeDepth(f, 0)
}

func (c Collection) validateFilterNodeDepth(f domain.Filter, depth int) error {
	if depth > domain.MaxFilterDepth {
		return fmt.Errorf("%w: filter nesting exceeds %d", domain.ErrValidation, domain.MaxFilterDepth)
	}
	switch f.Op {
	case domain.OpAnd, domain.OpOr:
		for _, child := range f.Children {
			if err := c.validateFilterNodeDepth(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	case domain.OpNot:
		if f.Child == nil {
			return fmt.Errorf("%w: not requires a child predicate", domain.ErrValidation)
		}
		return c.validateFilterNodeDepth(*f.Child, depth+1)
	}
	if domain.IsSystemTimeField(f.Field) {
		return domain.ValidateSystemTimeFilter(f)
	}
	fd, ok := c.ResolveField(f.Field)
	if !ok {
		return fmt.Errorf("%w: unknown field %q in collection %q", domain.ErrValidation, f.Field, c.Name)
	}
	op := f.Op
	if op == "" {
		op = domain.OpEq
	}
	switch op {
	case domain.OpIsNull:
		return nil
	case domain.OpHasAny:
		if fd.Type != "manyToMany" && fd.Type != "json" {
			return fmt.Errorf("%w: hasAny requires array/json field, got %q (%s)", domain.ErrValidation, f.Field, fd.Type)
		}
		return nil
	case domain.OpContains:
		if fd.Type == "json" || fd.Type == "manyToMany" || fd.Type == "boolean" || IsNumericType(fd.Type) {
			return fmt.Errorf("%w: contains requires string field, got %q (%s)", domain.ErrValidation, f.Field, fd.Type)
		}
		return nil
	case domain.OpLt, domain.OpLte, domain.OpGt, domain.OpGte, domain.OpRange:
		if !IsOrderedScalarType(fd.Type) || fd.Type == "boolean" {
			return fmt.Errorf("%w: %s requires ordered scalar field, got %q (%s)", domain.ErrValidation, op, f.Field, fd.Type)
		}
		return nil
	case domain.OpEq, domain.OpNe, domain.OpIn:
		if fd.Type == "json" || fd.Type == "manyToMany" {
			return fmt.Errorf("%w: %s requires scalar field, got %q (%s)", domain.ErrValidation, op, f.Field, fd.Type)
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown filter op %q", domain.ErrValidation, op)
	}
}

// ValidateSortFields checks that every OrderBy field exists and is sortable.
func (c Collection) ValidateSortFields(orderBy []domain.SortField) error {
	for _, sf := range orderBy {
		if domain.IsSystemTimeField(sf.Field) {
			continue
		}
		fd, ok := c.ResolveField(sf.Field)
		if !ok {
			return fmt.Errorf("%w: unknown orderBy field %q in collection %q", domain.ErrValidation, sf.Field, c.Name)
		}
		if !IsGroupableType(fd.Type) {
			return fmt.Errorf("%w: orderBy field %q has non-sortable type %q", domain.ErrValidation, sf.Field, fd.Type)
		}
	}
	return nil
}

// ValidateAggregateSpec checks spec structure, field existence, and field-type compatibility against c.
func (c Collection) ValidateAggregateSpec(spec domain.AggregateSpec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	if spec.Where != nil {
		if err := c.ValidateFilter(*spec.Where); err != nil {
			return err
		}
	}
	for _, grp := range spec.EffectiveGroups() {
		g := grp.Field
		if domain.IsSystemTimeField(g) {
			continue
		}
		fd, ok := c.ResolveField(g)
		if !ok {
			return fmt.Errorf("%w: unknown groupBy field %q in collection %q", domain.ErrValidation, g, c.Name)
		}
		if !IsGroupableType(fd.Type) {
			return fmt.Errorf("%w: groupBy field %q has non-groupable type %q", domain.ErrValidation, g, fd.Type)
		}
	}
	for _, m := range spec.Metrics {
		if m.Op == domain.AggCount && (m.Field == "" || m.Field == "*") {
			continue
		}
		fd, ok := c.ResolveField(m.Field)
		if !ok {
			return fmt.Errorf("%w: unknown metric field %q in collection %q", domain.ErrValidation, m.Field, c.Name)
		}
		switch m.Op {
		case domain.AggCount:
			// Non-null count works on any field type.
		case domain.AggSum, domain.AggAvg:
			if !IsNumericType(fd.Type) {
				return fmt.Errorf("%w: %s requires numeric field, got %q (%s)", domain.ErrValidation, m.Op, m.Field, fd.Type)
			}
		case domain.AggMin, domain.AggMax:
			if !IsOrderedScalarType(fd.Type) {
				return fmt.Errorf("%w: %s requires scalar field, got %q (%s)", domain.ErrValidation, m.Op, m.Field, fd.Type)
			}
		}
	}
	return nil
}
