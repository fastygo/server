// Package store holds helpers shared by store drivers.
package store

import (
	"context"

	"github.com/fastygo/server/pkg/domain"
)

// PageFunc runs one normalized page query.
type PageFunc func(ctx context.Context, datasetID, collection string, q domain.Query) (domain.Page, error)

// ListQuery runs lq through page queries, walking every page when lq has no limit.
func ListQuery(ctx context.Context, page PageFunc, datasetID, collection string, lq domain.ListQuery) (domain.Page, error) {
	q, all, err := lq.Query()
	if err != nil {
		return domain.Page{}, err
	}
	if !all {
		return page(ctx, datasetID, collection, q)
	}
	out := domain.Page{Records: []domain.Record{}}
	for {
		q.Limit = domain.MaxPageSize
		p, err := page(ctx, datasetID, collection, q)
		if err != nil {
			return domain.Page{}, err
		}
		out.Records = append(out.Records, p.Records...)
		if p.NextCursor == "" {
			return out, nil
		}
		q.Cursor = p.NextCursor
	}
}
