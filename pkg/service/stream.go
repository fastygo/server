package service

import (
	"context"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

// StreamBatchSize is the number of records loaded per cursor page while streaming.
const StreamBatchSize = 100

var _ ports.RecordStreamer = (*CoreService)(nil)

// StreamRecords calls fn for each matching record in ID order.
// It reads cursor pages of at most StreamBatchSize records, so memory stays bounded.
// Tenant scope, filters, and PII masking match ListRecordsQuery.
// A positive query limit caps the number of records delivered. A callback error stops the stream.
func (s *CoreService) StreamRecords(ctx context.Context, p domain.Principal, datasetID, collection string, q domain.ListQuery, fn func(domain.Record) error) error {
	if fn == nil {
		return fmt.Errorf("%w: stream callback is required", domain.ErrValidation)
	}
	remaining := q.Limit
	limited := q.Limit > 0
	cursor := q.Cursor
	for {
		batch := q
		batch.Cursor = cursor
		batch.Limit = StreamBatchSize
		if limited && remaining < batch.Limit {
			batch.Limit = remaining
		}
		page, err := s.ListRecordsQuery(ctx, p, datasetID, collection, batch)
		if err != nil {
			return err
		}
		for _, rec := range page.Records {
			if err := fn(rec); err != nil {
				return err
			}
		}
		if limited {
			remaining -= len(page.Records)
			if remaining <= 0 {
				return nil
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		cursor = page.NextCursor
	}
}
