package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

func (s *Store) RecordSyncConflicts(ctx context.Context, conflicts []domain.SyncConflict) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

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

func (s *Store) ListSyncConflicts(ctx context.Context, datasetID string) (_ []domain.SyncConflict, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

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
		if conflictVisible(ctx, c) {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

func (s *Store) ResolveSyncConflict(ctx context.Context, datasetID, collection, id string) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	return s.datasetTx(ctx, func(ctx context.Context) error {
		ex := s.conn(ctx)
		var raw string
		err := ex.QueryRowContext(ctx, s.q(`SELECT conflict_json FROM fastygo_sync_conflicts WHERE dataset_id = ? AND collection = ? AND id = ?`), datasetID, collection, id).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: sync conflict %s/%s", domain.ErrNotFound, collection, id)
		}
		if err != nil {
			return err
		}
		var c domain.SyncConflict
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return err
		}
		if !conflictVisible(ctx, c) {
			return fmt.Errorf("%w: sync conflict %s/%s", domain.ErrNotFound, collection, id)
		}
		if _, err := ex.ExecContext(ctx, s.q(`DELETE FROM fastygo_sync_conflicts WHERE dataset_id = ? AND collection = ? AND id = ?`), datasetID, collection, id); err != nil {
			return err
		}
		local, err := s.GetRecord(ctx, datasetID, collection, id)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if local, err = s.withAncestry(ctx, local); err != nil {
			return err
		}
		next, changed := domain.ResolveRecord(local, c)
		if !changed {
			return nil
		}
		rev, err := bumpDatasetRevisionExec(ctx, ex, s.dialect, datasetID)
		if err != nil {
			return err
		}
		if _, err := ex.ExecContext(ctx, s.q(`UPDATE fastygo_records SET version = ?, revision = ?, updated_at = ? WHERE dataset_id = ? AND collection = ? AND id = ?`),
			next.Version, rev, formatTime(next.UpdatedAt), datasetID, collection, id); err != nil {
			return err
		}
		return s.putAncestry(ctx, datasetID, collection, id, rev, next.Ancestry)
	}, datasetID)
}
