package sqlstore

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// PoolConfig controls database/sql connection pool limits for server databases (PostgreSQL, MariaDB).
type PoolConfig struct {
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
}

// DefaultPoolConfig returns safe defaults for networked SQL engines.
func DefaultPoolConfig() PoolConfig {
	return PoolConfig{
		MaxOpenConns:    25,
		MaxIdleConns:    5,
		ConnMaxLifetime: 5 * time.Minute,
	}
}

// ApplyPoolConfig applies non-zero pool settings to db.
func ApplyPoolConfig(db *sql.DB, cfg PoolConfig) {
	if db == nil {
		return
	}
	if cfg.MaxOpenConns > 0 {
		db.SetMaxOpenConns(cfg.MaxOpenConns)
	}
	if cfg.MaxIdleConns > 0 {
		db.SetMaxIdleConns(cfg.MaxIdleConns)
	}
	if cfg.ConnMaxLifetime > 0 {
		db.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	}
}

// Dialect encapsulates the minimal SQL syntax differences across SQLite, PostgreSQL, and MariaDB.
type Dialect interface {
	Name() string
	DriverName() string
	Bind(index int) string
	DDL() []string
	UpsertDatasetSQL() string
	UpsertRecordSQL() string
	UpsertTombstoneSQL() string
	InsertIdempotencyIgnoreSQL() string
	UpsertMediaBlobSQL() string
	IsUniqueViolation(err error) bool
}

// Rebind translates '?' placeholders into the dialect's native placeholder syntax (e.g. $1, $2 for PostgreSQL).
// Placeholders inside single-quoted string literals are left untouched.
func Rebind(query string, d Dialect) string {
	if d == nil || d.Bind(1) == "?" {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 16)
	inSingle := false
	idx := 1
	for i := 0; i < len(query); i++ {
		ch := query[i]
		if ch == '\'' {
			inSingle = !inSingle
			b.WriteByte(ch)
			continue
		}
		if ch == '?' && !inSingle {
			b.WriteString(d.Bind(idx))
			idx++
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// DollarBind returns PostgreSQL-style $N placeholders.
func DollarBind(index int) string {
	return fmt.Sprintf("$%d", index)
}
