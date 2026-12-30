package service

import (
	"context"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/ports"
)

func (s *CoreService) indexStore() (ports.IndexStore, error) {
	is, ok := s.records.(ports.IndexStore)
	if !ok {
		return nil, fmt.Errorf("%w: store does not support indexes", domain.ErrValidation)
	}
	return is, nil
}

// DatasetModel returns the parsed Entity v3 model bound to a dataset.
func (s *CoreService) DatasetModel(ctx context.Context, p domain.Principal, datasetID string) (entity.Model, error) {
	if _, inAction := scopeOf(ctx, datasetID); !inAction {
		if err := requireOn(p, datasetID, domain.CapSchemaRead); err != nil {
			return entity.Model{}, err
		}
	}
	return s.getModel(ctx, datasetID)
}

// EnsureIndex declares a secondary or unique index on a dataset collection.
func (s *CoreService) EnsureIndex(ctx context.Context, p domain.Principal, datasetID string, spec domain.IndexSpec) error {
	if err := requireOn(p, datasetID, domain.CapSchemaWrite); err != nil {
		return err
	}
	return s.ensureIndex(ctx, datasetID, spec)
}

func (s *CoreService) ensureIndex(ctx context.Context, datasetID string, spec domain.IndexSpec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	is, err := s.indexStore()
	if err != nil {
		return err
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return err
	}
	col, ok := model.CollectionByName(spec.Collection)
	if !ok {
		return fmt.Errorf("%w: unknown collection %q", domain.ErrNotFound, spec.Collection)
	}
	fields := append([]string(nil), spec.Fields...)
	for f := range spec.Where {
		fields = append(fields, f)
	}
	for _, f := range fields {
		if _, ok := col.FieldByName(f); !ok {
			return fmt.Errorf("%w: index %q references unknown field %q", domain.ErrValidation, spec.Name, f)
		}
	}
	return is.EnsureIndex(ctx, datasetID, spec)
}

// LookupIndex returns the records matching values on a declared index.
func (s *CoreService) LookupIndex(ctx context.Context, p domain.Principal, datasetID, collection, name string, values ...any) ([]domain.Record, error) {
	ctx = s.tenantScope(ctx, p)
	col, err := s.readable(ctx, p, datasetID, collection)
	if err != nil {
		return nil, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return nil, err
	}
	is, err := s.indexStore()
	if err != nil {
		return nil, err
	}
	spec, err := is.GetIndex(ctx, datasetID, collection, name)
	if err != nil {
		return nil, err
	}
	if len(values) != len(spec.Fields) {
		return nil, fmt.Errorf("%w: index %q expects %d values", domain.ErrValidation, name, len(spec.Fields))
	}
	pii := canPII(ctx, p, datasetID)
	if !pii {
		for _, f := range spec.Fields {
			if fd, _ := col.FieldByName(f); fd.IsPII() {
				return nil, fmt.Errorf("%w: index %q requires %s", domain.ErrForbidden, name, domain.CapPIIRead)
			}
		}
	}
	key, ok := spec.LookupKey(values...)
	if !ok {
		return []domain.Record{}, nil
	}
	rows, err := is.LookupIndex(ctx, datasetID, collection, name, key)
	if err != nil {
		return nil, err
	}
	if !pii {
		for i := range rows {
			rows[i] = redact(col, rows[i])
		}
	}
	return rows, nil
}

func (s *CoreService) readable(ctx context.Context, p domain.Principal, datasetID, collection string) (entity.Collection, error) {
	if err := requireOn(p, datasetID, domain.CapRecordsRead); err != nil {
		return entity.Collection{}, err
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return entity.Collection{}, err
	}
	col, ok := model.CollectionByName(collection)
	if !ok {
		return col, fmt.Errorf("%w: unknown collection %q", domain.ErrNotFound, collection)
	}
	if col.PII && !canPII(ctx, p, datasetID) {
		return col, fmt.Errorf("%w: collection %q requires %s", domain.ErrForbidden, collection, domain.CapPIIRead)
	}
	return col, nil
}
