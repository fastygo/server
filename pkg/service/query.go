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

// ListRecordsQuery returns records matching lq, ordered by ID.
// Filters, the tenant scope of p, and pagination are applied in that order.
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
	for _, f := range lq.Filters {
		fd, ok := col.FieldByName(f.Field)
		if !ok {
			return domain.Page{}, fmt.Errorf("%w: unknown filter field %q", domain.ErrValidation, f.Field)
		}
		if fd.IsPII() && !pii {
			return domain.Page{}, fmt.Errorf("%w: filter on %q requires %s", domain.ErrForbidden, f.Field, domain.CapPIIRead)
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
	qs, ok := s.records.(ports.QueryStore)
	if !ok {
		return domain.Page{}, fmt.Errorf("%w: store does not support filtered lists", domain.ErrValidation)
	}
	return store.ListQuery(ctx, qs.QueryRecords, datasetID, collection, lq)
}
