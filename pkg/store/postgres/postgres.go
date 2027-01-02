package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/fastygo/server/pkg/store/sqlstore"
)

// Dialect implements sqlstore.Dialect for PostgreSQL via pgx/v5/stdlib.
type Dialect struct{}

func (Dialect) Name() string          { return "postgres" }
func (Dialect) DriverName() string    { return "pgx" }
func (Dialect) Bind(index int) string { return sqlstore.DollarBind(index) }

func (Dialect) DDL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS fastygo_datasets (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			entity_model TEXT NOT NULL DEFAULT '',
			entity_fingerprint TEXT NOT NULL DEFAULT '',
			bindings_json TEXT NOT NULL DEFAULT '{}',
			revision BIGINT NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS fastygo_records (
			dataset_id TEXT NOT NULL,
			collection TEXT NOT NULL,
			id TEXT NOT NULL,
			version BIGINT NOT NULL,
			revision BIGINT NOT NULL,
			data_json JSONB NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (dataset_id, collection, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_fastygo_records_rev ON fastygo_records (dataset_id, revision)`,
		`CREATE TABLE IF NOT EXISTS fastygo_tombstones (
			dataset_id TEXT NOT NULL,
			collection TEXT NOT NULL,
			id TEXT NOT NULL,
			revision BIGINT NOT NULL,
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
			data BYTEA NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS fastygo_jobs (
			seq BIGSERIAL PRIMARY KEY,
			id TEXT NOT NULL,
			dataset_id TEXT NOT NULL,
			topic TEXT NOT NULL,
			payload_json JSONB NOT NULL,
			created_at TEXT NOT NULL
		)`,
	}
}

func (Dialect) UpsertDatasetSQL() string {
	return `INSERT INTO fastygo_datasets (id, name, entity_model, entity_fingerprint, bindings_json, revision, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name,
			entity_model = EXCLUDED.entity_model,
			entity_fingerprint = EXCLUDED.entity_fingerprint,
			bindings_json = EXCLUDED.bindings_json,
			revision = EXCLUDED.revision,
			updated_at = EXCLUDED.updated_at`
}

func (Dialect) UpsertRecordSQL() string {
	return `INSERT INTO fastygo_records (dataset_id, collection, id, version, revision, data_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (dataset_id, collection, id) DO UPDATE SET
			version = EXCLUDED.version,
			revision = EXCLUDED.revision,
			data_json = EXCLUDED.data_json,
			updated_at = EXCLUDED.updated_at`
}

func (Dialect) UpsertTombstoneSQL() string {
	return `INSERT INTO fastygo_tombstones (dataset_id, collection, id, revision, deleted_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (dataset_id, collection, id) DO UPDATE SET
			revision = EXCLUDED.revision,
			deleted_at = EXCLUDED.deleted_at`
}

func (Dialect) InsertIdempotencyIgnoreSQL() string {
	return `INSERT INTO fastygo_idempotency (dataset_id, idem_key, record_id) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`
}

func (Dialect) UpsertMediaBlobSQL() string {
	return `INSERT INTO fastygo_media_blobs (digest, data, created_at) VALUES (?, ?, ?) ON CONFLICT (digest) DO NOTHING`
}

func (Dialect) IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return true
	}
	return strings.Contains(err.Error(), "SQLSTATE 23505") || strings.Contains(err.Error(), "duplicate key value")
}

// Open connects to PostgreSQL with default pool limits and applies idempotent DDL migrations.
func Open(ctx context.Context, dsn string) (*sqlstore.Store, error) {
	return OpenWithPool(ctx, dsn, sqlstore.DefaultPoolConfig())
}

// OpenWithPool connects to PostgreSQL with explicit connection pool limits.
func OpenWithPool(ctx context.Context, dsn string, pool sqlstore.PoolConfig) (*sqlstore.Store, error) {
	return open(ctx, dsn, pool, false, nil)
}

// OpenWithOptions is like Open and applies opts, such as sqlstore.WithWriteGate,
// before running schema migrations.
func OpenWithOptions(ctx context.Context, dsn string, opts ...sqlstore.Option) (*sqlstore.Store, error) {
	return OpenWithPoolOptions(ctx, dsn, sqlstore.DefaultPoolConfig(), opts...)
}

// OpenWithPoolOptions is like OpenWithPool and applies opts before running schema migrations.
func OpenWithPoolOptions(ctx context.Context, dsn string, pool sqlstore.PoolConfig, opts ...sqlstore.Option) (*sqlstore.Store, error) {
	return open(ctx, dsn, pool, true, opts)
}

func open(ctx context.Context, dsn string, pool sqlstore.PoolConfig, withOptions bool, opts []sqlstore.Option) (*sqlstore.Store, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	sqlstore.ApplyPoolConfig(db, pool)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	var st *sqlstore.Store
	if withOptions {
		st, err = sqlstore.NewWithOptions(ctx, db, Dialect{}, opts...)
	} else {
		st, err = sqlstore.New(ctx, db, Dialect{})
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return st, nil
}
