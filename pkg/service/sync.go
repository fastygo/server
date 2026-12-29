package service

import (
	"context"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func (s *CoreService) conflictStore(ctx context.Context, p domain.Principal, datasetID string, capability domain.Capability) (ports.ConflictStore, error) {
	if err := requireOn(p, datasetID, capability); err != nil {
		return nil, err
	}
	if err := s.checkSnapshotPII(ctx, p, datasetID); err != nil {
		return nil, err
	}
	cs, ok := s.snapshots.(ports.ConflictStore)
	if !ok {
		return nil, fmt.Errorf("%w: store does not keep sync conflicts", domain.ErrValidation)
	}
	return cs, nil
}

// SyncConflicts lists unresolved sync conflicts of a dataset with both sides.
func (s *CoreService) SyncConflicts(ctx context.Context, p domain.Principal, datasetID string) ([]domain.SyncConflict, error) {
	cs, err := s.conflictStore(ctx, p, datasetID, domain.CapSnapshotRead)
	if err != nil {
		return nil, err
	}
	return cs.ListSyncConflicts(ctx, datasetID)
}

// ResolveSyncConflict drops a conflict entry after the host has written the resolved record.
func (s *CoreService) ResolveSyncConflict(ctx context.Context, p domain.Principal, datasetID, collection, id string) error {
	cs, err := s.conflictStore(ctx, p, datasetID, domain.CapSnapshotWrite)
	if err != nil {
		return err
	}
	return cs.ResolveSyncConflict(ctx, datasetID, collection, id)
}
