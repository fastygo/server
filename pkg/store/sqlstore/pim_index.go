package sqlstore

import (
	"context"
	"encoding/json"

	"github.com/fastygo/server/pkg/domain"
)

// ListIndexes returns the indexes declared on a dataset.
func (s *Store) ListIndexes(ctx context.Context, datasetID string) (_ []domain.IndexSpec, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	rows, err := s.conn(ctx).QueryContext(ctx, s.q("SELECT spec_json FROM fastygo_index_defs WHERE dataset_id = ? ORDER BY collection, name"), datasetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.IndexSpec{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var spec domain.IndexSpec
		if err := json.Unmarshal([]byte(raw), &spec); err != nil {
			return nil, err
		}
		out = append(out, spec)
	}
	return out, rows.Err()
}

// DropIndex removes an index definition and its entries. Missing indexes are ignored.
func (s *Store) DropIndex(ctx context.Context, datasetID, collection, name string) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	return s.datasetTx(ctx, func(ctx context.Context) error {
		ex := s.conn(ctx)
		for _, table := range []string{"fastygo_index_entries", "fastygo_index_defs"} {
			if _, err := ex.ExecContext(ctx, s.q("DELETE FROM "+table+" WHERE dataset_id = ? AND collection = ? AND name = ?"), datasetID, collection, name); err != nil {
				return err
			}
		}
		return nil
	}, datasetID)
}

// hideForeignDuplicate reports a duplicate ID owned by another tenant as not found,
// so the caller cannot learn that the ID exists. The lookup runs before the insert,
// because a unique violation aborts the surrounding PostgreSQL transaction.
func (s *Store) hideForeignDuplicate(ctx context.Context, rec domain.Record) error {
	var raw string
	err := s.conn(ctx).QueryRowContext(ctx, s.q("SELECT data_json FROM fastygo_records WHERE dataset_id = ? AND collection = ? AND id = ?"), rec.DatasetID, rec.Collection, rec.ID).Scan(&raw)
	if err != nil {
		return nil
	}
	var data map[string]any
	if json.Unmarshal([]byte(raw), &data) != nil {
		return nil
	}
	if !domain.InTenant(ctx, rec.DatasetID, rec.Collection, data) {
		return domain.ErrNotFound
	}
	return nil
}
