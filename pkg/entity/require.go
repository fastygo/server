package entity

import (
	"fmt"
	"slices"
	"strings"

	"github.com/fastygo/server/pkg/domain"
)

// Requirements collects schema compatibility problems for a profile.
type Requirements struct {
	model    Model
	owner    string
	problems []string
}

// Require starts a compatibility check on behalf of owner.
func (m Model) Require(owner string) *Requirements {
	return &Requirements{model: m, owner: owner}
}

// Collection requires a collection. An empty name is ignored.
func (r *Requirements) Collection(name string) *Requirements {
	if name == "" {
		return r
	}
	if _, ok := r.model.CollectionByName(name); !ok {
		r.fail("missing collection %q", name)
	}
	return r
}

// Field requires a field of one of the given types. Empty names are ignored.
func (r *Requirements) Field(collection, field string, types ...string) *Requirements {
	if collection == "" || field == "" {
		return r
	}
	col, ok := r.model.CollectionByName(collection)
	if !ok {
		return r
	}
	f, ok := col.FieldByName(field)
	if !ok {
		r.fail("missing field %q in %q", field, collection)
		return r
	}
	if len(types) > 0 && !slices.Contains(types, f.Type) {
		r.fail("field %q in %q has type %q, want %s", field, collection, f.Type, strings.Join(types, "|"))
	}
	return r
}

// Values requires an enum field to accept every given value.
func (r *Requirements) Values(collection, field string, values ...string) *Requirements {
	col, ok := r.model.CollectionByName(collection)
	if !ok {
		return r
	}
	f, ok := col.FieldByName(field)
	if !ok || f.Type != "enum" {
		return r
	}
	for _, v := range values {
		if !slices.Contains(f.EnumValues(), v) {
			r.fail("enum %q in %q lacks value %q", field, collection, v)
		}
	}
	return r
}

// Writable requires that every required field of collection is among written.
func (r *Requirements) Writable(collection string, written ...string) *Requirements {
	col, ok := r.model.CollectionByName(collection)
	if !ok {
		return r
	}
	for _, f := range col.Fields {
		if f.Required && !slices.Contains(written, f.Name) {
			r.fail("required field %q in %q is never written", f.Name, collection)
		}
	}
	return r
}

// Check records a custom problem when ok is false.
func (r *Requirements) Check(ok bool, format string, args ...any) *Requirements {
	if !ok {
		r.fail(format, args...)
	}
	return r
}

func (r *Requirements) fail(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if !slices.Contains(r.problems, msg) {
		r.problems = append(r.problems, msg)
	}
}

// Err returns every collected problem, or nil.
func (r *Requirements) Err() error {
	if len(r.problems) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s is incompatible with schema %q: %s", domain.ErrValidation, r.owner, r.model.Name, strings.Join(r.problems, "; "))
}
