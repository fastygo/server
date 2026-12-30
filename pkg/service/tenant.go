package service

import (
	"context"

	"github.com/fastygo/server/pkg/domain"
)

// SetTenantField sets the default record data field that holds the tenant ID
// for tenant-scoped principals. The default is domain.DefaultTenantField.
// An empty field disables the default: only collections with a tenant field
// registered by SetCollectionTenantField are tenant-scoped, and all other
// collections are shared. Setting a non-empty field restores the default.
func (s *CoreService) SetTenantField(field string) error {
	if field != "" {
		if err := domain.ValidateTenantField(field); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tenantField = field
	s.disableDefaultTenantField = field == ""
	return nil
}

// SetCollectionTenantField designates the tenant field of one dataset collection.
// An empty field marks the collection as shared, like SetCollectionShared.
// The last call for a collection wins.
func (s *CoreService) SetCollectionTenantField(datasetID, collection, field string) error {
	if field != "" {
		if err := domain.ValidateTenantField(field); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tenantFields == nil {
		s.tenantFields = make(map[string]string)
	}
	s.tenantFields[datasetID+"/"+collection] = field
	return nil
}

// SetCollectionShared marks one dataset collection as shared across tenants.
// Its records are never filtered, stamped, or patch-checked for a tenant,
// even for tenant-scoped principals. Capabilities and PII rules still apply.
func (s *CoreService) SetCollectionShared(datasetID, collection string) error {
	return s.SetCollectionTenantField(datasetID, collection, "")
}

// SetTenantStrict enables or disables fail-closed tenant mode.
// Strict mode is off by default. When it is on and the default tenant field
// is disabled by SetTenantField(""), tenant principals can access only
// collections with a registered tenant field or an explicit shared setting.
// Other collections return domain.ErrTenantUnconfigured.
func (s *CoreService) SetTenantStrict(strict bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tenantStrict = strict
}

// tenantScope binds ctx to the tenant of p. Principals without a tenant leave ctx unchanged,
// unless ctx already carries a scope (for example inside a module action).
func (s *CoreService) tenantScope(ctx context.Context, p domain.Principal) context.Context {
	id := domain.PrincipalTenant(p)
	if id == "" {
		return ctx
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	scope := domain.TenantScope{ID: id, Field: s.tenantField, DisableDefaultField: s.disableDefaultTenantField, Strict: s.tenantStrict}
	if len(s.tenantFields) > 0 {
		scope.Fields = make(map[string]string, len(s.tenantFields))
		for k, v := range s.tenantFields {
			scope.Fields[k] = v
		}
	}
	return domain.WithTenantScope(ctx, scope)
}
