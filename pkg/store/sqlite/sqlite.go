package sqlite

import (
	"context"
	"database/sql"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/fastygo/server/internal/storeinit"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

// Dialect implements sqlstore.Dialect for pure-Go SQLite (modernc.org/sqlite).
type Dialect struct{}

func (Dialect) Name() string       { return "sqlite" }
func (Dialect) DriverName() string { return "sqlite" }
func (Dialect) Bind(_ int) string  { return "?" }

func (Dialect) DDL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS fastygo_datasets (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			entity_model TEXT NOT NULL DEFAULT '',
			entity_fingerprint TEXT NOT NULL DEFAULT '',
			bindings_json TEXT NOT NULL DEFAULT '{}',
			revision INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS fastygo_records (
			dataset_id TEXT NOT NULL,
			collection TEXT NOT NULL,
			id TEXT NOT NULL,
			version INTEGER NOT NULL,
			revision INTEGER NOT NULL,
			data_json TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (dataset_id, collection, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_fastygo_records_rev ON fastygo_records (dataset_id, revision)`,
		`CREATE TABLE IF NOT EXISTS fastygo_tombstones (
			dataset_id TEXT NOT NULL,
			collection TEXT NOT NULL,
			id TEXT NOT NULL,
			revision INTEGER NOT NULL,
			deleted_at TEXT NOT NULL,
			PRIMARY KEY (dataset_id, collection, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_fastygo_tombstones_rev ON fastygo_tombstones (dataset_id, revision)`,
		`CREATE TABLE IF NOT EXISTS fastygo_idempotency (
			dataset_id TEXT NOT NULL,
			idem_key TEXT NOT NULL,
			record_id TEXT NOT NULL,
			PRIMARY KEY (dataset_id, idem_key)
		)`,
		`CREATE TABLE IF NOT EXISTS fastygo_media_blobs (
			digest TEXT PRIMARY KEY,
			data BLOB NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS fastygo_jobs (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			id TEXT NOT NULL,
			dataset_id TEXT NOT NULL,
			topic TEXT NOT NULL,
			payload_json TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
	}
}

func (Dialect) UpsertDatasetSQL() string {
	return `INSERT INTO fastygo_datasets (id, name, entity_model, entity_fingerprint, bindings_json, revision, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			entity_model = excluded.entity_model,
			entity_fingerprint = excluded.entity_fingerprint,
			bindings_json = excluded.bindings_json,
			revision = excluded.revision,
			updated_at = excluded.updated_at`
}

func (Dialect) UpsertRecordSQL() string {
	return `INSERT INTO fastygo_records (dataset_id, collection, id, version, revision, data_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(dataset_id, collection, id) DO UPDATE SET
			version = excluded.version,
			revision = excluded.revision,
			data_json = excluded.data_json,
			updated_at = excluded.updated_at`
}

func (Dialect) UpsertTombstoneSQL() string {
	return `INSERT INTO fastygo_tombstones (dataset_id, collection, id, revision, deleted_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(dataset_id, collection, id) DO UPDATE SET
			revision = excluded.revision,
			deleted_at = excluded.deleted_at`
}

func (Dialect) InsertIdempotencyIgnoreSQL() string {
	return `INSERT OR IGNORE INTO fastygo_idempotency (dataset_id, idem_key, record_id) VALUES (?, ?, ?)`
}

func (Dialect) UpsertMediaBlobSQL() string {
	return `INSERT OR IGNORE INTO fastygo_media_blobs (digest, data, created_at) VALUES (?, ?, ?)`
}

func (Dialect) IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "PRIMARY KEY constraint failed")
}

// Open opens a pure-Go SQLite database, enables WAL and busy_timeout, and runs schema migrations.
func Open(ctx context.Context, dsn string) (*sqlstore.Store, error) {
	return open(ctx, dsn, false, nil)
}

// OpenWithOptions is like Open and applies opts, such as sqlstore.WithWriteGate,
// before enabling WAL and running schema migrations.
func OpenWithOptions(ctx context.Context, dsn string, opts ...sqlstore.Option) (*sqlstore.Store, error) {
	return open(ctx, dsn, true, opts)
}

func open(ctx context.Context, dsn string, withOptions bool, opts []sqlstore.Option) (*sqlstore.Store, error) {
	if strings.TrimSpace(dsn) == "" {
		dsn = ":memory:"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Single connection prevents SQLITE_BUSY under concurrent writes and preserves :memory: DBs.
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;`); err != nil {
		_ = db.Close()
		return nil, err
	}
	wal := func(ctx context.Context) error {
		if !strings.Contains(dsn, ":memory:") {
			_, _ = db.ExecContext(ctx, `PRAGMA journal_mode = WAL;`)
		}
		return nil
	}
	if withOptions {
		st, err := sqlstore.NewWithOptions(storeinit.WithPrelude(ctx, wal), db, Dialect{}, opts...)
		if err != nil {
			_ = db.Close()
			return nil, err
		}
		return st, nil
	}
	_ = wal(ctx)
	st, err := sqlstore.New(ctx, db, Dialect{})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return st, nil
}
