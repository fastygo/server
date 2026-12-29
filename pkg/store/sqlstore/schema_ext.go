package sqlstore

import (
	"context"
	"fmt"
	"strings"
)

// extTable renders a portable CREATE TABLE statement.
// Placeholders: {id} identifier, {key} hash key, {text} long text, {int} integer.
func (s *Store) extTable(name, body string) string {
	id, key, text, integer, suffix := "TEXT", "TEXT", "TEXT", "INTEGER", ""
	switch s.dialect.Name() {
	case "postgres":
		integer = "BIGINT"
	case "mariadb":
		id, key, text, integer = "VARCHAR(64)", "CHAR(64)", "LONGTEXT", "BIGINT"
		suffix = " ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin"
	}
	r := strings.NewReplacer("{id}", id, "{key}", key, "{text}", text, "{int}", integer)
	return "CREATE TABLE IF NOT EXISTS " + name + " (" + r.Replace(body) + ")" + suffix
}

func (s *Store) execAll(ctx context.Context, stmts ...string) error {
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("sqlstore(%s) schema extension: %w", s.dialect.Name(), err)
		}
	}
	return nil
}

func (s *Store) createExtensions(ctx context.Context) error {
	if err := s.execAll(ctx,
		s.extTable("fastygo_index_defs", `dataset_id {id} NOT NULL, collection {id} NOT NULL, name {id} NOT NULL,
			spec_json {text} NOT NULL, PRIMARY KEY (dataset_id, collection, name)`),
	); err != nil {
		return err
	}
	if err := s.execAll(ctx,
		s.extTable("fastygo_dataset_locks", "dataset_id {id} PRIMARY KEY"),
		strings.Replace(s.extTable("fastygo_record_ancestry", `dataset_id {id} NOT NULL, collection {id} NOT NULL, id {id} NOT NULL,
			revision {int} NOT NULL, ancestry_json {text} NOT NULL, PRIMARY KEY (dataset_id, collection, id)`), " COLLATE=utf8mb4_bin", "", 1),
		s.extTable("fastygo_sync_conflicts", `dataset_id {id} NOT NULL, collection {id} NOT NULL, id {id} NOT NULL,
			conflict_json {text} NOT NULL, PRIMARY KEY (dataset_id, collection, id)`),
	); err != nil {
		return err
	}
	if err := s.createIndexed(ctx, "fastygo_index_entries", `dataset_id {id} NOT NULL, collection {id} NOT NULL, name {id} NOT NULL,
			record_id {id} NOT NULL, idx_key {key} NOT NULL, uniq_key {key} NULL,
			PRIMARY KEY (dataset_id, collection, name, record_id),
			UNIQUE (dataset_id, collection, name, uniq_key)`,
		"idx_fastygo_index_lookup", "dataset_id, collection, name, idx_key"); err != nil {
		return err
	}
	if s.dialect.Name() == "postgres" {
		if err := s.execAll(ctx, `CREATE INDEX IF NOT EXISTS idx_fastygo_records_page ON fastygo_records (dataset_id, collection, (id COLLATE "C"))`); err != nil {
			return err
		}
	}
	return s.createIndexed(ctx, "fastygo_job_state", `seq {int} PRIMARY KEY, attempts {int} NOT NULL,
		available_at {int} NOT NULL, lease_token {id} NOT NULL, dead {int} NOT NULL,
		last_error {text} NOT NULL, idem_hash {key} NULL, idem_key {text} NOT NULL, UNIQUE (idem_hash)`,
		"idx_fastygo_job_state_ready", "dead, available_at")
}

// createIndexed creates a table together with one secondary index.
func (s *Store) createIndexed(ctx context.Context, table, body, index, cols string) error {
	if s.dialect.Name() == "mariadb" {
		return s.execAll(ctx, s.extTable(table, body+", INDEX "+index+" ("+cols+")"))
	}
	return s.execAll(ctx, s.extTable(table, body), "CREATE INDEX IF NOT EXISTS "+index+" ON "+table+" ("+cols+")")
}
