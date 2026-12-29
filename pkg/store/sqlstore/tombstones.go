package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

func (s *Store) upgradeTombstones(ctx context.Context) error {
	has := func() bool {
		rows, err := s.db.QueryContext(ctx, "SELECT version FROM fastygo_tombstones WHERE 1 = 0")
		if err != nil {
			return false
		}
		rows.Close()
		return true
	}
	if has() {
		return nil
	}
	stmt := "ALTER TABLE fastygo_tombstones ADD COLUMN version INTEGER NOT NULL DEFAULT 0"
	switch s.dialect.Name() {
	case "postgres", "mariadb":
		stmt = "ALTER TABLE fastygo_tombstones ADD COLUMN IF NOT EXISTS version BIGINT NOT NULL DEFAULT 0"
	}
	if _, err := s.db.ExecContext(ctx, stmt); err != nil && !has() {
		return fmt.Errorf("sqlstore(%s) upgrade tombstones: %w", s.dialect.Name(), err)
	}
	return nil
}

func (s *Store) putTombstone(ctx context.Context, datasetID string, tb domain.Tombstone) error {
	ex := s.conn(ctx)
	if _, err := ex.ExecContext(ctx, s.q(s.dialect.UpsertTombstoneSQL()),
		datasetID, tb.Collection, tb.ID, tb.Revision, formatTime(tb.DeletedAt)); err != nil {
		return err
	}
	if _, err := ex.ExecContext(ctx, s.q(`UPDATE fastygo_tombstones SET version = ? WHERE dataset_id = ? AND collection = ? AND id = ?`),
		tb.Version, datasetID, tb.Collection, tb.ID); err != nil {
		return err
	}
	return s.putAncestry(ctx, datasetID, tb.Collection, tb.ID, tb.Revision, tb.Ancestry)
}

func (s *Store) getTombstone(ctx context.Context, datasetID, collection, id string) (domain.Tombstone, bool, error) {
	tb := domain.Tombstone{Collection: collection, ID: id}
	err := s.conn(ctx).QueryRowContext(ctx, s.q(
		`SELECT revision, version FROM fastygo_tombstones WHERE dataset_id = ? AND collection = ? AND id = ?`,
	), datasetID, collection, id).Scan(&tb.Revision, &tb.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return tb, false, nil
	}
	return tb, err == nil, err
}
