package service

import (
	"context"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
)

type indexLister interface {
	ListIndexes(ctx context.Context, datasetID string) ([]domain.IndexSpec, error)
}

type indexDropper interface {
	DropIndex(ctx context.Context, datasetID, collection, name string) error
}

func (s *CoreService) ensureSchemaIndexes(ctx context.Context, datasetID string, model entity.Model) error {
	is, err := s.indexStore()
	if err != nil {
		return nil
	}
	want := map[string]domain.IndexSpec{}
	for _, col := range model.Collections {
		for _, spec := range col.UniqueWithIndexes() {
			want[spec.Collection+"/"+spec.Name] = spec
		}
	}
	if lister, ok := is.(indexLister); ok {
		existing, err := lister.ListIndexes(ctx, datasetID)
		if err != nil {
			return err
		}
		if dropper, ok := is.(indexDropper); ok {
			for _, spec := range existing {
				if len(spec.Name) < len("entity_idx_") || spec.Name[:len("entity_idx_")] != "entity_idx_" {
					continue
				}
				if _, keep := want[spec.Collection+"/"+spec.Name]; !keep {
					if err := dropper.DropIndex(ctx, datasetID, spec.Collection, spec.Name); err != nil {
						return err
					}
				}
			}
		}
	}
	for _, spec := range want {
		if err := is.EnsureIndex(ctx, datasetID, spec); err != nil {
			return err
		}
	}
	return nil
}
