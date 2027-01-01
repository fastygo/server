package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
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

// upgradeTombstoneData adds the deleted record body to tombstones, so tenant-scoped
// snapshot exports can tell which tenant a deleted record belonged to.
func (s *Store) upgradeTombstoneData(ctx context.Context) error {
	has := func() bool {
		rows, err := s.db.QueryContext(ctx, "SELECT data_json FROM fastygo_tombstones WHERE 1 = 0")
		if err != nil {
			return false
		}
		rows.Close()
		return true
	}
	if has() {
		return nil
	}
	stmt := "ALTER TABLE fastygo_tombstones ADD COLUMN data_json TEXT NULL"
	switch s.dialect.Name() {
	case "postgres":
		stmt = "ALTER TABLE fastygo_tombstones ADD COLUMN IF NOT EXISTS data_json TEXT NULL"
	case "mariadb":
		stmt = "ALTER TABLE fastygo_tombstones ADD COLUMN IF NOT EXISTS data_json LONGTEXT NULL"
	}
	if _, err := s.db.ExecContext(ctx, stmt); err != nil && !has() {
		return fmt.Errorf("sqlstore(%s) upgrade tombstone data: %w", s.dialect.Name(), err)
	}
	return nil
}

// putTombstoneSID stores a tombstone under storage ID sid; tb.ID is the public ID.
func (s *Store) putTombstoneSID(ctx context.Context, datasetID string, tb domain.Tombstone, sid string, data map[string]any) error {
	ex := s.conn(ctx)
	if _, err := ex.ExecContext(ctx, s.q(s.dialect.UpsertTombstoneSQL()),
		datasetID, tb.Collection, sid, tb.Revision, formatTime(tb.DeletedAt)); err != nil {
		return err
	}
	field, _, err := s.tenantFieldFor(ctx, datasetID, tb.Collection)
	if err != nil {
		return err
	}
	if _, err := ex.ExecContext(ctx, s.q(`UPDATE fastygo_tombstones SET version = ?, public_id = ?, tenant_key = ? WHERE dataset_id = ? AND collection = ? AND id = ?`),
		tb.Version, tb.ID, tenantKeyOf(field, data), datasetID, tb.Collection, sid); err != nil {
		return err
	}
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if _, err := ex.ExecContext(ctx, s.q(`UPDATE fastygo_tombstones SET data_json = ? WHERE dataset_id = ? AND collection = ? AND id = ?`),
			string(raw), datasetID, tb.Collection, sid); err != nil {
			return err
		}
	}
	return s.putAncestry(ctx, datasetID, tb.Collection, sid, tb.Revision, tb.Ancestry)
}

// tombstoneData returns the stored body of a deleted record by storage ID, or nil when unknown.
func (s *Store) tombstoneData(ctx context.Context, datasetID, collection, sid string) (map[string]any, error) {
	var raw sql.NullString
	err := s.conn(ctx).QueryRowContext(ctx, s.q(
		`SELECT data_json FROM fastygo_tombstones WHERE dataset_id = ? AND collection = ? AND id = ?`,
	), datasetID, collection, sid).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !raw.Valid) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(raw.String), &data); err != nil {
		return nil, err
	}
	return data, nil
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
