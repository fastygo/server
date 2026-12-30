package sqlstore

import (
	"context"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

// tenantCond returns a SQL predicate restricting rows of datasetID/collection to the
// tenant scope of ctx. It returns an empty condition when ctx has no tenant scope
// or the collection is shared.
func (s *Store) tenantCond(ctx context.Context, datasetID, collection string) (string, []any, error) {
	scope, ok := domain.TenantScopeFrom(ctx)
	if !ok {
		return "", nil, nil
	}
	if err := scope.CheckCollection(datasetID, collection); err != nil {
		return "", nil, err
	}
	field := scope.FieldFor(datasetID, collection)
	if field == "" {
		return "", nil, nil
	}
	if err := domain.ValidateTenantField(field); err != nil {
		return "", nil, err
	}
	cond, args := s.jsonEquals(field, scope.ID)
	return cond, args, nil
}

// andTenant appends the tenant predicate to a WHERE clause.
func (s *Store) andTenant(ctx context.Context, where string, args []any, datasetID, collection string) (string, []any, error) {
	cond, targs, err := s.tenantCond(ctx, datasetID, collection)
	if err != nil || cond == "" {
		return where, args, err
	}
	return where + " AND " + cond, append(args, targs...), nil
}

func hiddenRecord(datasetID, collection, id string) error {
	return fmt.Errorf("%w: record %s/%s/%s", domain.ErrNotFound, datasetID, collection, id)
}
