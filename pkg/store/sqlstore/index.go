package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

var _ ports.IndexStore = (*Store)(nil)

const recordCols = "COALESCE(r.public_id, r.id), r.dataset_id, r.collection, r.version, r.revision, r.data_json, r.created_at, r.updated_at"

func (s *Store) EnsureIndex(ctx context.Context, datasetID string, spec domain.IndexSpec) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if err := spec.Validate(); err != nil {
		return err
	}
	return s.datasetTx(ctx, func(ctx context.Context) error {
		if _, err := s.GetDataset(ctx, datasetID); err != nil {
			return err
		}
		existing, err := s.GetIndex(ctx, datasetID, spec.Collection, spec.Name)
		if err == nil && existing.Equal(spec) {
			return nil
		}
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		ex := s.conn(ctx)
		for _, table := range []string{"fastygo_index_defs", "fastygo_index_entries"} {
			if _, err := ex.ExecContext(ctx, s.q("DELETE FROM "+table+" WHERE dataset_id = ? AND collection = ? AND name = ?"),
				datasetID, spec.Collection, spec.Name); err != nil {
				return err
			}
		}
		raw, _ := json.Marshal(spec)
		if _, err := ex.ExecContext(ctx, s.q("INSERT INTO fastygo_index_defs (dataset_id, collection, name, spec_json) VALUES (?, ?, ?, ?)"),
			datasetID, spec.Collection, spec.Name, string(raw)); err != nil {
			return err
		}
		recs, err := s.ListRecords(ctx, datasetID, spec.Collection)
		if err != nil {
			return err
		}
		for _, rec := range recs {
			if err := s.insertEntry(ctx, spec, rec); err != nil {
				return err
			}
		}
		return nil
	}, datasetID)
}

func (s *Store) GetIndex(ctx context.Context, datasetID, collection, name string) (_ domain.IndexSpec, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	var raw string
	err := s.conn(ctx).QueryRowContext(ctx, s.q("SELECT spec_json FROM fastygo_index_defs WHERE dataset_id = ? AND collection = ? AND name = ?"),
		datasetID, collection, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.IndexSpec{}, fmt.Errorf("%w: index %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return domain.IndexSpec{}, err
	}
	var spec domain.IndexSpec
	err = json.Unmarshal([]byte(raw), &spec)
	return spec, err
}

func (s *Store) LookupIndex(ctx context.Context, datasetID, collection, name, key string) (_ []domain.Record, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	where, args, err := s.andTenant(ctx, `r.dataset_id = ? AND r.collection = ? AND r.id IN (SELECT e.record_id FROM fastygo_index_entries e
		WHERE e.dataset_id = ? AND e.collection = ? AND e.name = ? AND e.idx_key = ?)`,
		[]any{datasetID, collection, datasetID, collection, name, key}, datasetID, collection)
	if err != nil {
		return nil, err
	}
	return s.queryRecords(ctx, "SELECT "+recordCols+" FROM fastygo_records r WHERE "+where+" ORDER BY r.id ASC", args...)
}

func (s *Store) queryRecords(ctx context.Context, query string, args ...any) ([]domain.Record, error) {
	rows, err := s.conn(ctx).QueryContext(ctx, s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Record, 0)
	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *Store) indexes(ctx context.Context, datasetID, collection string) ([]domain.IndexSpec, error) {
	rows, err := s.conn(ctx).QueryContext(ctx, s.q("SELECT spec_json FROM fastygo_index_defs WHERE dataset_id = ? AND collection = ?"), datasetID, collection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.IndexSpec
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

func (s *Store) insertEntry(ctx context.Context, spec domain.IndexSpec, rec domain.Record) error {
	sid, err := s.storageIDOf(ctx, rec)
	if err != nil {
		return err
	}
	return s.insertEntrySID(ctx, spec, rec, sid)
}

func (s *Store) insertEntrySID(ctx context.Context, spec domain.IndexSpec, rec domain.Record, sid string) error {
	key, ok := spec.Key(rec.Data)
	if !ok {
		return nil
	}
	var uniq any
	if spec.Unique {
		uniq = key
	}
	_, err := s.conn(ctx).ExecContext(ctx, s.q(`INSERT INTO fastygo_index_entries (dataset_id, collection, name, record_id, idx_key, uniq_key)
		VALUES (?, ?, ?, ?, ?, ?)`), rec.DatasetID, rec.Collection, spec.Name, sid, key, uniq)
	if s.dialect.IsUniqueViolation(err) {
		return fmt.Errorf("%w: unique index %q on %q", domain.ErrDuplicate, spec.Name, rec.Collection)
	}
	return err
}

func (s *Store) dropEntries(ctx context.Context, datasetID, collection, sid string) error {
	specs, err := s.indexes(ctx, datasetID, collection)
	if err != nil {
		return err
	}
	return s.dropSpecEntries(ctx, specs, datasetID, collection, sid)
}

// dropSpecEntries addresses rows by their full primary key.
func (s *Store) dropSpecEntries(ctx context.Context, specs []domain.IndexSpec, datasetID, collection, id string) error {
	for _, spec := range specs {
		if _, err := s.conn(ctx).ExecContext(ctx, s.q("DELETE FROM fastygo_index_entries WHERE dataset_id = ? AND collection = ? AND name = ? AND record_id = ?"),
			datasetID, collection, spec.Name, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) reindex(ctx context.Context, rec domain.Record) error {
	specs, err := s.indexes(ctx, rec.DatasetID, rec.Collection)
	if err != nil || len(specs) == 0 {
		return err
	}
	sid, err := s.storageIDOf(ctx, rec)
	if err != nil {
		return err
	}
	if err := s.dropSpecEntries(ctx, specs, rec.DatasetID, rec.Collection, sid); err != nil {
		return err
	}
	for _, spec := range specs {
		if err := s.insertEntrySID(ctx, spec, rec, sid); err != nil {
			return err
		}
	}
	return nil
}

// reindexSnapshot rebuilds index entries for every record touched by a snapshot.
func (s *Store) reindexSnapshot(ctx context.Context, snap domain.Snapshot) error {
	touched := map[string][]string{}
	for col, list := range snap.Collections {
		for _, rec := range list {
			touched[col] = append(touched[col], rec.ID)
		}
	}
	for _, tb := range snap.Tombstones {
		touched[tb.Collection] = append(touched[tb.Collection], tb.ID)
	}
	for col, ids := range touched {
		specs, err := s.indexes(ctx, snap.DatasetID, col)
		if err != nil {
			return err
		}
		if len(specs) == 0 {
			continue
		}
		for _, id := range ids {
			for _, table := range []string{"fastygo_records", "fastygo_tombstones"} {
				stored, err := s.rowsWithPublicID(ctx, table, snap.DatasetID, col, id)
				if err != nil {
					return err
				}
				for _, row := range stored {
					if err := s.dropSpecEntries(ctx, specs, snap.DatasetID, col, row.storageID); err != nil {
						return err
					}
				}
			}
		}
		for _, id := range ids {
			live, err := s.rowsWithPublicID(ctx, "fastygo_records", snap.DatasetID, col, id)
			if err != nil {
				return err
			}
			for _, row := range live {
				rec, err := s.scanStored(ctx, snap.DatasetID, col, row.storageID)
				if err != nil {
					return err
				}
				for _, spec := range specs {
					if err := s.insertEntrySID(ctx, spec, rec, row.storageID); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}
