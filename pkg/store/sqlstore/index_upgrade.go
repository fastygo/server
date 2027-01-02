package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

const emptyIndexMigration = "index-empty-strings-v1"

type upgradeIndex struct {
	datasetID string
	spec      domain.IndexSpec
}

// upgradeEmptyIndexes adds index entries for records whose empty-string key parts
// were previously left out of the index.
func (s *Store) upgradeEmptyIndexes(ctx context.Context) error {
	if err := s.execAll(ctx, s.extTable("fastygo_data_migrations", "name {id} PRIMARY KEY")); err != nil {
		return err
	}
	done, err := s.emptyIndexMigrationDone(ctx)
	if err != nil || done {
		return err
	}
	return s.migrationTx(ctx, func(ctx context.Context) error {
		done, err := s.emptyIndexMigrationDone(ctx)
		if err != nil || done {
			return err
		}
		defs, err := s.upgradeIndexes(ctx)
		if err != nil {
			return err
		}
		for _, def := range defs {
			if err := s.backfillEmptyIndex(ctx, def); err != nil {
				return fmt.Errorf("sqlstore(%s) backfill index %q on %q/%q: %w", s.dialect.Name(), def.spec.Name, def.datasetID, def.spec.Collection, err)
			}
		}
		_, err = s.conn(ctx).ExecContext(ctx, s.q("INSERT INTO fastygo_data_migrations (name) VALUES (?)"), emptyIndexMigration)
		return err
	})
}

func (s *Store) emptyIndexMigrationDone(ctx context.Context) (bool, error) {
	var name string
	err := s.conn(ctx).QueryRowContext(ctx, s.q("SELECT name FROM fastygo_data_migrations WHERE name = ?"), emptyIndexMigration).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) upgradeIndexes(ctx context.Context) ([]upgradeIndex, error) {
	rows, err := s.conn(ctx).QueryContext(ctx, "SELECT dataset_id, spec_json FROM fastygo_index_defs ORDER BY dataset_id, collection, name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []upgradeIndex
	for rows.Next() {
		var def upgradeIndex
		var raw string
		if err := rows.Scan(&def.datasetID, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &def.spec); err != nil {
			return nil, err
		}
		out = append(out, def)
	}
	return out, rows.Err()
}

func (s *Store) backfillEmptyIndex(ctx context.Context, def upgradeIndex) error {
	rows, err := s.conn(ctx).QueryContext(ctx, s.q(`SELECT `+recordCols+` FROM fastygo_records r
		 WHERE r.dataset_id = ? AND r.collection = ?
		 AND NOT EXISTS (SELECT 1 FROM fastygo_index_entries e
		   WHERE e.dataset_id = r.dataset_id AND e.collection = r.collection AND e.name = ? AND e.record_id = r.id)
		 ORDER BY r.id`),
		def.datasetID, def.spec.Collection, def.spec.Name)
	if err != nil {
		return err
	}
	var recs []domain.Record
	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			rows.Close()
			return err
		}
		recs = append(recs, rec)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, rec := range recs {
		if err := s.insertEntry(ctx, def.spec, rec); err != nil {
			return fmt.Errorf("record %q: %w", rec.ID, err)
		}
	}
	return nil
}
