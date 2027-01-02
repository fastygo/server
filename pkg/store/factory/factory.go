package factory

import (
	"context"
	"fmt"
	"strings"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/postgres"
	"github.com/fastygo/server/pkg/store/sqlite"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

// Open instantiates a ports.Store from a DSN scheme:
//   - "" or "memory://"           -> in-memory store
//   - "sqlite://..." or "file:..." -> pure-Go SQLite store
//   - "postgres://..." / "postgresql://..." -> PostgreSQL (pgx) store
func Open(ctx context.Context, dsn string) (ports.Store, error) {
	return open(ctx, dsn, false, nil)
}

// OpenWithOptions is like Open and applies opts to SQLite and PostgreSQL stores.
// In-memory stores reject SQL options because they do not enforce a write gate.
func OpenWithOptions(ctx context.Context, dsn string, opts ...sqlstore.Option) (ports.Store, error) {
	return open(ctx, dsn, true, opts)
}

func open(ctx context.Context, dsn string, withOptions bool, opts []sqlstore.Option) (ports.Store, error) {
	trimmed := strings.TrimSpace(dsn)
	switch {
	case trimmed == "", trimmed == "memory://":
		if withOptions && len(opts) > 0 {
			return nil, fmt.Errorf("%w: store options require a SQL store", domain.ErrValidation)
		}
		return memory.NewStore(), nil
	case strings.HasPrefix(trimmed, "sqlite://"):
		if withOptions {
			return sqlite.OpenWithOptions(ctx, strings.TrimPrefix(trimmed, "sqlite://"), opts...)
		}
		return sqlite.Open(ctx, strings.TrimPrefix(trimmed, "sqlite://"))
	case strings.HasPrefix(trimmed, "file:"), trimmed == ":memory:":
		if withOptions {
			return sqlite.OpenWithOptions(ctx, trimmed, opts...)
		}
		return sqlite.Open(ctx, trimmed)
	case strings.HasPrefix(trimmed, "postgres://"), strings.HasPrefix(trimmed, "postgresql://"):
		if withOptions {
			return postgres.OpenWithOptions(ctx, trimmed, opts...)
		}
		return postgres.Open(ctx, trimmed)
	default:
		return nil, fmt.Errorf("%w: unsupported store DSN scheme %q", domain.ErrValidation, dsn)
	}
}
