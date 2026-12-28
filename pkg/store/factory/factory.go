package factory

import (
	"context"
	"fmt"
	"strings"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/mariadb"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/postgres"
	"github.com/fastygo/server/pkg/store/sqlite"
)

// Open instantiates a ports.Store from a DSN scheme:
//   - "" or "memory://"           -> in-memory store
//   - "sqlite://..." or "file:..." -> pure-Go SQLite store
//   - "postgres://..." / "postgresql://..." -> PostgreSQL (pgx) store
//   - "mariadb://..." / "mysql://..."       -> MariaDB/MySQL store
func Open(ctx context.Context, dsn string) (ports.Store, error) {
	trimmed := strings.TrimSpace(dsn)
	switch {
	case trimmed == "", trimmed == "memory://":
		return memory.NewStore(), nil
	case strings.HasPrefix(trimmed, "sqlite://"):
		return sqlite.Open(ctx, strings.TrimPrefix(trimmed, "sqlite://"))
	case strings.HasPrefix(trimmed, "file:"), trimmed == ":memory:":
		return sqlite.Open(ctx, trimmed)
	case strings.HasPrefix(trimmed, "postgres://"), strings.HasPrefix(trimmed, "postgresql://"):
		return postgres.Open(ctx, trimmed)
	case strings.HasPrefix(trimmed, "mariadb://"), strings.HasPrefix(trimmed, "mysql://"):
		return mariadb.Open(ctx, trimmed)
	default:
		return nil, fmt.Errorf("%w: unsupported store DSN scheme %q", domain.ErrValidation, dsn)
	}
}
