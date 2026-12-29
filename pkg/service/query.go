package service

import (
	"context"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

// QueryRecords returns one filtered page of records.
func (s *CoreService) QueryRecords(ctx context.Context, p domain.Principal, datasetID, collection string, q domain.Query) (domain.Page, error) {
	col, err := s.readable(ctx, p, datasetID, collection)
	if err != nil {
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
