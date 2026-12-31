package ports

import (
	"context"

	"github.com/fastygo/server/pkg/domain"
)

// RecordStreamer iterates matching records in ID order without loading the whole result.
type RecordStreamer interface {
	StreamRecords(ctx context.Context, p domain.Principal, datasetID, collection string, q domain.ListQuery, fn func(domain.Record) error) error
}
