package ports

import (
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
)

// DatasetModule is optionally implemented by modules that validate a dataset
// schema and declare the records they manage.
type DatasetModule interface {
	Module
	// Bind checks compatibility with model and returns the module's binding.
	Bind(model entity.Model) (ModuleBinding, error)
}

// ModuleBinding describes what a module owns inside one dataset.
type ModuleBinding struct {
	Guards  []WriteGuard
	Indexes []domain.IndexSpec
}

// WriteGuard restricts generic CRUD writes to a collection.
type WriteGuard struct {
	Collection string
	// Managed makes the whole collection writable only through the module's actions.
	Managed bool
	Fields  map[string]FieldGuard
}

// FieldGuard restricts generic writes to one field.
type FieldGuard struct {
	// Initial lists the values accepted on create. The first value is the default.
	Initial []string
	// LockedWhen forbids changes only while the stored record matches these values.
	// When empty, the field can never be changed through generic CRUD.
	LockedWhen map[string]string
}
