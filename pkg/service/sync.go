package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

// validateSnapshotRecords checks every imported record against the active Entity v3 schema.
func (s *CoreService) validateSnapshotRecords(ctx context.Context, snap domain.Snapshot) error {
	ds, err := s.datasets.GetDataset(ctx, snap.DatasetID)
	if err != nil {
		return err
	}
	if ds.EntityFingerprint != "" && ds.EntityFingerprint != snap.EntityFingerprint {
		return fmt.Errorf("%w: dataset=%q snapshot=%q", domain.ErrFingerprintMismatch, ds.EntityFingerprint, snap.EntityFingerprint)
	}
	for col, rows := range snap.Collections {
		if len(rows) == 0 {
			continue
		}
		model, err := s.getModel(ctx, snap.DatasetID)
		if err != nil {
			return err
		}
		if _, ok := model.CollectionByName(col); !ok {
			return fmt.Errorf("%w: snapshot has unknown collection %q", domain.ErrValidation, col)
		}
		for _, r := range rows {
			if err := model.ValidateRecord(col, r.Data, false); err != nil {
				return fmt.Errorf("snapshot record %s/%s: %w", col, r.ID, err)
			}
		}
	}
	return nil
}

// keepConflicts persists sync conflicts once the rejected import has rolled back.
func (s *CoreService) keepConflicts(ctx context.Context, err error) error {
	var ce *domain.SyncConflictError
	if !errors.As(err, &ce) {
		return err
	}
	if cs, ok := s.snapshots.(ports.ConflictStore); ok {
		if recErr := cs.RecordSyncConflicts(ctx, ce.Conflicts); recErr != nil {
			return errors.Join(err, recErr)
		}
	}
	return err
}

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
	return cs.ListSyncConflicts(s.tenantScope(ctx, p), datasetID)
}

// SetSyncMode selects how ApplySnapshot combines records that already exist locally.
// The default domain.SyncCausal uses record ancestry; domain.SyncMirror orders by version only.
func (s *CoreService) SetSyncMode(mode domain.SyncMode) error {
	if mode != domain.SyncCausal && mode != domain.SyncMirror {
		return fmt.Errorf("%w: unknown sync mode %q", domain.ErrValidation, mode)
	}
	s.mu.Lock()
	s.syncMode = mode
	s.mu.Unlock()
	return nil
}

// ResolveSyncConflict drops a conflict entry after the host has written the resolved record.
// The current local record becomes a new version that descends from both sides.
func (s *CoreService) ResolveSyncConflict(ctx context.Context, p domain.Principal, datasetID, collection, id string) error {
	cs, err := s.conflictStore(ctx, p, datasetID, domain.CapSnapshotWrite)
	if err != nil {
		return err
	}
	return cs.ResolveSyncConflict(s.tenantScope(ctx, p), datasetID, collection, id)
}
