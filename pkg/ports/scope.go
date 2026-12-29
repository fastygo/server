package ports

import (
	"context"
	"slices"
)

type datasetScopeKey struct{}

// WithDatasets declares the datasets a following WithinTx touches.
// Stores may then lock only those datasets instead of the whole database.
func WithDatasets(ctx context.Context, datasetIDs ...string) context.Context {
	ids := slices.Clone(datasetIDs)
	slices.Sort(ids)
	return context.WithValue(ctx, datasetScopeKey{}, slices.Compact(ids))
}

// DatasetScope returns the sorted dataset IDs declared by WithDatasets.
func DatasetScope(ctx context.Context) []string {
	ids, _ := ctx.Value(datasetScopeKey{}).([]string)
	return ids
}
