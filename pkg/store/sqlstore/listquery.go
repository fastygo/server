package sqlstore

import (
	"context"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store"
)

var _ ports.RecordLister = (*Store)(nil)

// ListRecordsQuery lists records matching lq. Filters and the tenant scope of ctx
// are applied before pagination.
func (s *Store) ListRecordsQuery(ctx context.Context, datasetID, collection string, lq domain.ListQuery) (domain.Page, error) {
	return store.ListQuery(ctx, s.QueryRecords, datasetID, collection, lq)
}
