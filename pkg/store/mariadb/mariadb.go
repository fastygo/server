package mariadb

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/fastygo/server/pkg/store/sqlstore"
)

// Dialect implements sqlstore.Dialect for MariaDB / MySQL via go-sql-driver/mysql.
// Composite primary keys stay <= 191 characters (<= 764 bytes under utf8mb4) for full InnoDB compatibility.
type Dialect struct{}

func (Dialect) Name() string       { return "mariadb" }
func (Dialect) DriverName() string { return "mysql" }
func (Dialect) Bind(_ int) string  { return "?" }

func (Dialect) DDL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS fastygo_datasets (
			id VARCHAR(64) PRIMARY KEY,
			name VARCHAR(255) NOT NULL,
			entity_model LONGTEXT NOT NULL,
			entity_fingerprint VARCHAR(128) NOT NULL DEFAULT '',
			bindings_json LONGTEXT NOT NULL,
			revision BIGINT NOT NULL DEFAULT 0,
			created_at VARCHAR(64) NOT NULL,
			updated_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS fastygo_records (
			dataset_id VARCHAR(64) NOT NULL,
			collection VARCHAR(64) NOT NULL,
			id VARCHAR(63) NOT NULL,
			version BIGINT NOT NULL,
			revision BIGINT NOT NULL,
			data_json LONGTEXT NOT NULL,
			created_at VARCHAR(64) NOT NULL,
			updated_at VARCHAR(64) NOT NULL,
			PRIMARY KEY (dataset_id, collection, id),
			INDEX idx_fastygo_records_rev (dataset_id, revision)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS fastygo_tombstones (
			dataset_id VARCHAR(64) NOT NULL,
			collection VARCHAR(64) NOT NULL,
			id VARCHAR(63) NOT NULL,
			revision BIGINT NOT NULL,
			deleted_at VARCHAR(64) NOT NULL,
			PRIMARY KEY (dataset_id, collection, id),
			INDEX idx_fastygo_tombstones_rev (dataset_id, revision)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS fastygo_idempotency (
			dataset_id VARCHAR(64) NOT NULL,
			idem_key VARCHAR(127) NOT NULL,
			record_id VARCHAR(63) NOT NULL,
			PRIMARY KEY (dataset_id, idem_key)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS fastygo_media_blobs (
			digest VARCHAR(128) PRIMARY KEY,
			data LONGBLOB NOT NULL,
			created_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS fastygo_jobs (
			seq BIGINT AUTO_INCREMENT PRIMARY KEY,
			id VARCHAR(128) NOT NULL,
			dataset_id VARCHAR(64) NOT NULL,
			topic VARCHAR(128) NOT NULL,
			payload_json LONGTEXT NOT NULL,
			created_at VARCHAR(64) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	}
}

func (Dialect) UpsertDatasetSQL() string {
	return `INSERT INTO fastygo_datasets (id, name, entity_model, entity_fingerprint, bindings_json, revision, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			name = VALUES(name),
			entity_model = VALUES(entity_model),
			entity_fingerprint = VALUES(entity_fingerprint),
			bindings_json = VALUES(bindings_json),
			revision = VALUES(revision),
			updated_at = VALUES(updated_at)`
}

func (Dialect) UpsertRecordSQL() string {
	return `INSERT INTO fastygo_records (dataset_id, collection, id, version, revision, data_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			version = VALUES(version),
			revision = VALUES(revision),
			data_json = VALUES(data_json),
			updated_at = VALUES(updated_at)`
}

func (Dialect) UpsertTombstoneSQL() string {
	return `INSERT INTO fastygo_tombstones (dataset_id, collection, id, revision, deleted_at)
		VALUES (?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			revision = VALUES(revision),
			deleted_at = VALUES(deleted_at)`
}

func (Dialect) InsertIdempotencyIgnoreSQL() string {
	return `INSERT IGNORE INTO fastygo_idempotency (dataset_id, idem_key, record_id) VALUES (?, ?, ?)`
}

func (Dialect) UpsertMediaBlobSQL() string {
	return `INSERT IGNORE INTO fastygo_media_blobs (digest, data, created_at) VALUES (?, ?, ?)`
}

func (Dialect) IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var myErr *mysql.MySQLError
	if errors.As(err, &myErr) && myErr.Number == 1062 {
		return true
	}
	return strings.Contains(err.Error(), "Error 1062") || strings.Contains(err.Error(), "Duplicate entry")
}

// NormalizeDSN ensures utf8mb4 and parseTime=true for MariaDB/MySQL DSNs.
func NormalizeDSN(dsn string) string {
	dsn = strings.TrimPrefix(dsn, "mariadb://")
	dsn = strings.TrimPrefix(dsn, "mysql://")
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	if !strings.Contains(dsn, "parseTime=") {
		dsn += sep + "parseTime=true"
		sep = "&"
	}
	if !strings.Contains(dsn, "charset=") {
		dsn += sep + "charset=utf8mb4"
	}
	return dsn
}

// Open connects to MariaDB/MySQL with default pool limits and applies idempotent DDL migrations.
func Open(ctx context.Context, dsn string) (*sqlstore.Store, error) {
	return OpenWithPool(ctx, dsn, sqlstore.DefaultPoolConfig())
}

// OpenWithPool connects to MariaDB/MySQL with explicit connection pool limits.
func OpenWithPool(ctx context.Context, dsn string, pool sqlstore.PoolConfig) (*sqlstore.Store, error) {
	db, err := sql.Open("mysql", NormalizeDSN(dsn))
	if err != nil {
		return nil, err
	}
	sqlstore.ApplyPoolConfig(db, pool)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	st, err := sqlstore.New(ctx, db, Dialect{})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return st, nil
}
