package domain

import (
	"fmt"
	"strings"
)

// Role is a dataset-scoped permission level.
type Role string

const (
	RoleRead  Role = "read"
	RoleWrite Role = "write"
	RoleAdmin Role = "admin"

	// AllDatasets grants a role on every dataset.
	AllDatasets = "*"
)

var roleCaps = map[Role][]Capability{
	RoleRead:  {CapSchemaRead, CapRecordsRead},
	RoleWrite: {CapSchemaRead, CapRecordsRead, CapRecordsWrite, CapActionsExecute, CapMutationIntake},
	RoleAdmin: {CapSchemaRead, CapRecordsRead, CapRecordsWrite, CapActionsExecute, CapMutationIntake,
		CapSchemaWrite, CapSnapshotRead, CapSnapshotWrite},
}

// Grant assigns a role on one dataset (or AllDatasets).
type Grant struct {
	Dataset string `json:"dataset"`
	Role    Role   `json:"role"`
	PII     bool   `json:"pii,omitempty"`
}

// DatasetScoped is implemented by principals whose capabilities depend on the dataset.
type DatasetScoped interface {
	HasOn(datasetID string, cap Capability) bool
}

// CanOn reports whether p holds cap on datasetID.
// Unscoped principals keep their global capabilities.
func CanOn(p Principal, datasetID string, cap Capability) bool {
	if p == nil {
		return false
	}
	if s, ok := p.(DatasetScoped); ok {
		return s.HasOn(datasetID, cap)
	}
	return p.Has(cap)
}

// ScopedPrincipal holds per-dataset grants and denies everything not granted.
type ScopedPrincipal struct {
	id     string
	grants map[string]map[Capability]bool
}

// NewScopedPrincipal validates grants and builds an immutable ScopedPrincipal.
func NewScopedPrincipal(id string, grants ...Grant) (ScopedPrincipal, error) {
	if strings.TrimSpace(id) == "" {
		return ScopedPrincipal{}, fmt.Errorf("%w: principal id is required", ErrValidation)
	}
	out := ScopedPrincipal{id: id, grants: make(map[string]map[Capability]bool, len(grants))}
	for _, g := range grants {
		caps, ok := roleCaps[g.Role]
		if !ok {
			return ScopedPrincipal{}, fmt.Errorf("%w: unknown role %q", ErrValidation, g.Role)
		}
		if g.Dataset != AllDatasets && !slugRe.MatchString(g.Dataset) {
			return ScopedPrincipal{}, fmt.Errorf("%w: invalid grant dataset %q", ErrValidation, g.Dataset)
		}
		set := out.grants[g.Dataset]
		if set == nil {
			set = make(map[Capability]bool, len(caps)+1)
			out.grants[g.Dataset] = set
		}
		for _, c := range caps {
			set[c] = true
		}
		if g.PII {
			set[CapPIIRead] = true
		}
	}
	return out, nil
}

func (p ScopedPrincipal) ID() string { return p.id }

// Has reports whether any grant includes cap.
func (p ScopedPrincipal) Has(cap Capability) bool {
	for _, set := range p.grants {
		if set[cap] {
			return true
		}
	}
	return false
}

func (p ScopedPrincipal) HasOn(datasetID string, cap Capability) bool {
	return p.grants[datasetID][cap] || p.grants[AllDatasets][cap]
}

// Restrict returns a copy limited to the capabilities held by ceiling.
func (p ScopedPrincipal) Restrict(ceiling Principal) ScopedPrincipal {
	out := ScopedPrincipal{id: p.id, grants: make(map[string]map[Capability]bool, len(p.grants))}
	for ds, set := range p.grants {
		next := make(map[Capability]bool, len(set))
		for c := range set {
			if ceiling.Has(c) {
				next[c] = true
			}
		}
		out.grants[ds] = next
	}
	return out
}
