package service

import (
	"context"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store"
)

// QueryRecords returns one filtered page of records.
func (s *CoreService) QueryRecords(ctx context.Context, p domain.Principal, datasetID, collection string, q domain.Query) (domain.Page, error) {
	ctx = s.tenantScope(ctx, p)
	col, err := s.readable(ctx, p, datasetID, collection)
	if err != nil {
		return domain.Page{}, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Page{}, err
	}
	qs, ok := s.records.(ports.QueryStore)
	if !ok {
		return domain.Page{}, fmt.Errorf("%w: store does not support queries", domain.ErrValidation)
	}
	pii := canPII(ctx, p, datasetID)
	for f := range q.Filter {
		fd, ok := col.FieldByName(f)
		if !ok {
			return domain.Page{}, fmt.Errorf("%w: unknown filter field %q", domain.ErrValidation, f)
		}
		if fd.IsPII() && !pii {
			return domain.Page{}, fmt.Errorf("%w: filter on %q requires %s", domain.ErrForbidden, f, domain.CapPIIRead)
		}
	}
	page, err := qs.QueryRecords(ctx, datasetID, collection, q)
	if err != nil {
		return domain.Page{}, err
	}
	if !pii {
		for i := range page.Records {
			page.Records[i] = redact(col, page.Records[i])
		}
	}
	return page, nil
}

// HasIndex reports whether a named index exists on a dataset collection.
func (s *CoreService) HasIndex(ctx context.Context, datasetID, collection, name string) bool {
	is, err := s.indexStore()
	if err != nil {
		return false
	}
	_, err = is.GetIndex(ctx, datasetID, collection, name)
	return err == nil
}

// ListRecordsQuery returns records matching lq.
// Filters, predicates, the tenant scope of p, ordering, and pagination are applied in that order.
// A zero Limit returns every matching record, like ListRecords.
func (s *CoreService) ListRecordsQuery(ctx context.Context, p domain.Principal, datasetID, collection string, lq domain.ListQuery) (domain.Page, error) {
	ctx = s.tenantScope(ctx, p)
	col, err := s.readable(ctx, p, datasetID, collection)
	if err != nil {
		return domain.Page{}, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Page{}, err
	}
	pii := canPII(ctx, p, datasetID)
	if err := lq.ValidateFilters(); err != nil {
		return domain.Page{}, err
	}
	checkFilter := func(f string) error {
		fd, ok := col.ResolveField(f)
		if !ok {
			return fmt.Errorf("%w: unknown filter field %q", domain.ErrValidation, f)
		}
		if (fd.IsPII() || col.PII) && !pii {
			return fmt.Errorf("%w: filter on %q requires %s", domain.ErrForbidden, f, domain.CapPIIRead)
		}
		return nil
	}
	// Plain equality filters always address record data fields, including createdAt and updatedAt.
	plain := make(map[string]bool, len(lq.Filters))
	for _, f := range lq.Filters {
		if f.Field == "" || plain[f.Field] {
			continue
		}
		plain[f.Field] = true
		if err := checkFilter(f.Field); err != nil {
			return domain.Page{}, err
		}
	}
	for _, f := range lq.FilterFieldsAll() {
		if plain[f] || domain.IsSystemTimeField(f) {
			continue
		}
		if err := checkFilter(f); err != nil {
			return domain.Page{}, err
		}
	}
	for _, f := range lq.SortFields() {
		if domain.IsSystemTimeField(f) {
			continue
		}
		fd, ok := col.ResolveField(f)
		if !ok {
			return domain.Page{}, fmt.Errorf("%w: unknown orderBy field %q", domain.ErrValidation, f)
		}
		if (fd.IsPII() || col.PII) && !pii {
			return domain.Page{}, fmt.Errorf("%w: orderBy on %q requires %s", domain.ErrForbidden, f, domain.CapPIIRead)
		}
	}
	if err := col.ValidateSortFields(lq.OrderBy); err != nil {
		return domain.Page{}, err
	}
	for _, pred := range lq.Predicates {
		if err := col.ValidateFilter(pred); err != nil {
			return domain.Page{}, err
		}
	}
	page, err := s.listQuery(ctx, datasetID, collection, lq)
	if err != nil {
		return domain.Page{}, err
	}
	if !pii {
		for i := range page.Records {
			page.Records[i] = redact(col, page.Records[i])
		}
	}
	return page, nil
}

func (s *CoreService) listQuery(ctx context.Context, datasetID, collection string, lq domain.ListQuery) (domain.Page, error) {
	if ls, ok := s.records.(ports.RecordLister); ok {
		return ls.ListRecordsQuery(ctx, datasetID, collection, lq)
	}
	if len(lq.Predicates) > 0 || len(lq.OrderBy) > 0 || lq.Offset > 0 {
		return domain.Page{}, fmt.Errorf("%w: store does not support list filters or ordering", domain.ErrValidation)
	}
	qs, ok := s.records.(ports.QueryStore)
	if !ok {
		return domain.Page{}, fmt.Errorf("%w: store does not support filtered lists", domain.ErrValidation)
	}
	return store.ListQuery(ctx, qs.QueryRecords, datasetID, collection, lq)
}

// Aggregate runs a SQL-pushed aggregation query over a collection.
// Tenant scope, RBAC, Entity v3 field/type validation, and PII rules are enforced before execution.
func (s *CoreService) Aggregate(ctx context.Context, p domain.Principal, datasetID, collection string, spec domain.AggregateSpec) (domain.AggregateResult, error) {
	ctx = s.tenantScope(ctx, p)
	col, err := s.readable(ctx, p, datasetID, collection)
	if err != nil {
		return domain.AggregateResult{}, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.AggregateResult{}, err
	}
	agg, ok := s.records.(ports.RecordAggregator)
	if !ok {
		return domain.AggregateResult{}, fmt.Errorf("%w: store does not support aggregations", domain.ErrValidation)
	}
	if err := col.ValidateAggregateSpec(spec); err != nil {
		return domain.AggregateResult{}, err
	}
	pii := canPII(ctx, p, datasetID)
	if col.PII && !pii {
		return domain.AggregateResult{}, fmt.Errorf("%w: aggregate on PII collection %q requires %s", domain.ErrForbidden, collection, domain.CapPIIRead)
	}
	for _, f := range spec.ReferencedFields() {
		fd, ok := col.ResolveField(f)
		if ok && fd.IsPII() && !pii {
			return domain.AggregateResult{}, fmt.Errorf("%w: aggregate on %q requires %s", domain.ErrForbidden, f, domain.CapPIIRead)
		}
	}
	return agg.Aggregate(ctx, datasetID, collection, spec)
}
