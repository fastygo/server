package domain

import (
	"context"
	"maps"
	"slices"
)

type keepRevisionsKey struct{}

// WithPreservedRevisions makes snapshot imports run with ctx keep incoming revisions.
// It is meant for copying a store, such as migration, not for replication.
func WithPreservedRevisions(ctx context.Context) context.Context {
	return context.WithValue(ctx, keepRevisionsKey{}, true)
}

// ImportCursor assigns local revisions to the changes an import applies.
type ImportCursor struct {
	revision int64
	keep     bool
}

// NewImportCursor starts an import at the local dataset revision.
func NewImportCursor(ctx context.Context, local int64, snap Snapshot) *ImportCursor {
	keep := false
	if ctx != nil {
		keep, _ = ctx.Value(keepRevisionsKey{}).(bool)
	}
	if keep {
		local = max(local, snap.Revision)
	}
	return &ImportCursor{revision: local, keep: keep}
}

// Next returns the revision to store for an applied change.
func (c *ImportCursor) Next(incoming int64) int64 {
	if c.keep {
		return incoming
	}
	c.revision++
	return c.revision
}

// Revision returns the dataset revision after the import.
func (c *ImportCursor) Revision() int64 { return c.revision }

// CollectionNames returns the snapshot's collection names in sorted order.
func (s Snapshot) CollectionNames() []string { return slices.Sorted(maps.Keys(s.Collections)) }

// SameDeletion reports whether t and other describe the same deletion.
func (t Tombstone) SameDeletion(other Tombstone) bool {
	if t.Version > 0 || other.Version > 0 {
		return t.Version == other.Version
	}
	return t.Revision == other.Revision
}
