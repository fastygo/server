package migrate

import (
	"context"
	"fmt"

	"github.com/fastygo/server/pkg/ports"
)

// Report summarizes a cross-driver dataset migration.
type Report struct {
	Datasets   int
	Records    int
	Tombstones int
}

// CopyDataset migrates one dataset (metadata, Entity v3 schema, all records, and tombstones)
// from any source ports.Store (e.g. sqlite) to any destination ports.Store (e.g. postgres or mariadb).
func CopyDataset(ctx context.Context, src, dst ports.Store, datasetID string) (Report, error) {
	ds, err := src.GetDataset(ctx, datasetID)
	if err != nil {
		return Report{}, fmt.Errorf("read source dataset %q: %w", datasetID, err)
	}
	if err := dst.SaveDataset(ctx, ds); err != nil {
		return Report{}, fmt.Errorf("write target dataset %q: %w", datasetID, err)
	}
	snap, err := src.ExportSnapshot(ctx, datasetID, 0)
	if err != nil {
		return Report{}, fmt.Errorf("export source snapshot %q: %w", datasetID, err)
	}
	if err := dst.ApplySnapshot(ctx, snap); err != nil {
		return Report{}, fmt.Errorf("apply target snapshot %q: %w", datasetID, err)
	}
	var recCount int
	for _, rows := range snap.Collections {
		recCount += len(rows)
	}
	return Report{
		Datasets:   1,
		Records:    recCount,
		Tombstones: len(snap.Tombstones),
	}, nil
}

// CopyAll migrates every dataset from src to dst atomically per dataset.
func CopyAll(ctx context.Context, src, dst ports.Store) (Report, error) {
	datasets, err := src.ListDatasets(ctx)
	if err != nil {
		return Report{}, err
	}
	var total Report
	for _, ds := range datasets {
		rep, err := CopyDataset(ctx, src, dst, ds.ID)
		if err != nil {
			return total, err
		}
		total.Datasets += rep.Datasets
		total.Records += rep.Records
		total.Tombstones += rep.Tombstones
	}
	return total, nil
}
