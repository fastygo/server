package domain

import (
	"context"
	"fmt"
	"regexp"
)

// DefaultTenantField is the record data field that holds the tenant ID
// when no other field is configured.
const DefaultTenantField = "tenant_id"

var tenantFieldRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

// TenantAware is implemented by principals bound to one tenant.
// Principals that do not implement it, or return an empty ID, are not tenant-scoped.
type TenantAware interface {
	TenantID() string
}

// PrincipalTenant returns the tenant ID of p, or "" when p is not tenant-scoped.
func PrincipalTenant(p Principal) string {
	if t, ok := p.(TenantAware); ok {
		return t.TenantID()
	}
	return ""
}

type tenantPrincipal struct {
	Principal
	tenant string
}

// WithTenant returns a principal that keeps every capability of p and is bound to tenantID.
// An empty tenantID returns p unchanged. Dataset-scoped principals keep their per-dataset grants.
func WithTenant(p Principal, tenantID string) Principal {
	if tenantID == "" || p == nil {
		return p
	}
	return tenantPrincipal{Principal: p, tenant: tenantID}
}

func (p tenantPrincipal) TenantID() string { return p.tenant }

// HasOn forwards dataset-scoped checks to the wrapped principal.
func (p tenantPrincipal) HasOn(datasetID string, cap Capability) bool {
	return CanOn(p.Principal, datasetID, cap)
}

// TenantScope binds store calls to one tenant. Records are matched on a field
// inside their Entity v3 data, designated per dataset and collection.
type TenantScope struct {
	ID string
	// Field is the default tenant field; empty means DefaultTenantField
	// unless DisableDefaultField is set.
	Field string
	// Fields overrides Field per "dataset/collection". An empty value marks
	// the collection as shared across tenants.
	Fields map[string]string
	// DisableDefaultField shares every collection that has no entry in Fields.
	DisableDefaultField bool
	// Strict rejects access to collections that neither have a tenant field
	// nor are explicitly shared.
	Strict bool
}

// CheckCollection reports whether the scope allows access to one collection.
// Only a strict scope without a default field rejects collections that are
// not listed in Fields.
func (s TenantScope) CheckCollection(datasetID, collection string) error {
	if !s.Strict || !s.DisableDefaultField {
		return nil
	}
	if _, ok := s.Fields[datasetID+"/"+collection]; ok {
		return nil
	}
	return fmt.Errorf("%w: %s/%s", ErrTenantUnconfigured, datasetID, collection)
}

// CheckTenantCollection checks the tenant scope of ctx, if any, for access to a collection.
func CheckTenantCollection(ctx context.Context, datasetID, collection string) error {
	scope, ok := TenantScopeFrom(ctx)
	if !ok {
		return nil
	}
	return scope.CheckCollection(datasetID, collection)
}

// FieldFor returns the tenant field of one dataset collection,
// or "" when the collection is shared across tenants.
func (s TenantScope) FieldFor(datasetID, collection string) string {
	if f, ok := s.Fields[datasetID+"/"+collection]; ok {
		return f
	}
	if s.DisableDefaultField {
		return ""
	}
	if s.Field != "" {
		return s.Field
	}
	return DefaultTenantField
}

// ValidateTenantField reports whether field is a safe record field name.
func ValidateTenantField(field string) error {
	if !tenantFieldRe.MatchString(field) {
		return fmt.Errorf("%w: invalid tenant field %q", ErrValidation, field)
	}
	return nil
}

type tenantScopeKey struct{}

// WithTenantScope binds ctx to scope. An empty scope ID leaves ctx unchanged.
func WithTenantScope(ctx context.Context, scope TenantScope) context.Context {
	if scope.ID == "" {
		return ctx
	}
	return context.WithValue(ctx, tenantScopeKey{}, scope)
}

// TenantScopeFrom returns the tenant scope bound to ctx, if any.
func TenantScopeFrom(ctx context.Context) (TenantScope, bool) {
	s, ok := ctx.Value(tenantScopeKey{}).(TenantScope)
	return s, ok && s.ID != ""
}

// InTenant reports whether record data belongs to the tenant scope of ctx.
// Without a scope, and in shared collections, every record is visible.
func InTenant(ctx context.Context, datasetID, collection string, data map[string]any) bool {
	scope, ok := TenantScopeFrom(ctx)
	if !ok {
		return true
	}
	if scope.CheckCollection(datasetID, collection) != nil {
		return false
	}
	field := scope.FieldFor(datasetID, collection)
	if field == "" {
		return true
	}
	got, valid := IndexValue(data[field])
	return valid && got == scope.ID
}

// StampTenant sets the tenant field of data to the tenant scope of ctx.
// It fails when data already names a different tenant.
func StampTenant(ctx context.Context, datasetID, collection string, data map[string]any) (map[string]any, error) {
	scope, ok := TenantScopeFrom(ctx)
	if !ok {
		return data, nil
	}
	if err := scope.CheckCollection(datasetID, collection); err != nil {
		return nil, err
	}
	field := scope.FieldFor(datasetID, collection)
	if field == "" {
		return data, nil
	}
	if err := ValidateTenantField(field); err != nil {
		return nil, err
	}
	if v, present := data[field]; present && v != nil {
		if got, valid := IndexValue(v); !valid || got != scope.ID {
			return nil, fmt.Errorf("%w: %s must equal the principal tenant", ErrValidation, field)
		}
	}
	out := make(map[string]any, len(data)+1)
	for k, v := range data {
		out[k] = v
	}
	out[field] = scope.ID
	return out, nil
}

// CheckTenantPatch rejects a patch that touches the tenant field under a tenant scope.
func CheckTenantPatch(ctx context.Context, datasetID, collection string, patch map[string]any) error {
	scope, ok := TenantScopeFrom(ctx)
	if !ok {
		return nil
	}
	if err := scope.CheckCollection(datasetID, collection); err != nil {
		return err
	}
	field := scope.FieldFor(datasetID, collection)
	if field == "" {
		return nil
	}
	if _, present := patch[field]; present {
		return fmt.Errorf("%w: tenant field %q cannot be changed", ErrValidation, field)
	}
	return nil
}
