package sqlstore

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

func (s *Store) RecordSyncConflicts(ctx context.Context, conflicts []domain.SyncConflict) error {
	if len(conflicts) == 0 {
		return nil
	}
	ids := make([]string, 0, len(conflicts))
	for _, c := range conflicts {
		ids = append(ids, c.DatasetID)
	}
	return s.datasetTx(ctx, func(ctx context.Context) error {
		ex := s.conn(ctx)
		for _, c := range conflicts {
			raw, err := json.Marshal(c)
			if err != nil {
				return err
			}
			if _, err := ex.ExecContext(ctx, s.q(`DELETE FROM fastygo_sync_conflicts WHERE dataset_id = ? AND collection = ? AND id = ?`), c.DatasetID, c.Collection, c.ID); err != nil {
				return err
			}
			if _, err := ex.ExecContext(ctx, s.q(`INSERT INTO fastygo_sync_conflicts (dataset_id, collection, id, conflict_json) VALUES (?, ?, ?, ?)`), c.DatasetID, c.Collection, c.ID, string(raw)); err != nil {
				return err
			}
		}
		return nil
	}, ids...)
}

func (s *Store) ListSyncConflicts(ctx context.Context, datasetID string) ([]domain.SyncConflict, error) {
	rows, err := s.conn(ctx).QueryContext(ctx, s.q(`SELECT conflict_json FROM fastygo_sync_conflicts WHERE dataset_id = ? ORDER BY collection ASC, id ASC`), datasetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.SyncConflict{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var c domain.SyncConflict
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) ResolveSyncConflict(ctx context.Context, datasetID, collection, id string) error {
	return s.datasetTx(ctx, func(ctx context.Context) error {
		res, err := s.conn(ctx).ExecContext(ctx, s.q(`DELETE FROM fastygo_sync_conflicts WHERE dataset_id = ? AND collection = ? AND id = ?`), datasetID, collection, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: sync conflict %s/%s", domain.ErrNotFound, collection, id)
		}
		return nil
	}, datasetID)
}
