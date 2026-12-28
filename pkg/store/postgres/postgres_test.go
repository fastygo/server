package postgres_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/postgres"
	"github.com/fastygo/server/pkg/store/sqlstore"
	"github.com/fastygo/server/pkg/store/storetest"
)

func TestPostgresDialectContract(t *testing.T) {
	d := postgres.Dialect{}
	if d.Name() != "postgres" || d.DriverName() != "pgx" {
		t.Fatalf("unexpected dialect identity: %s/%s", d.Name(), d.DriverName())
	}
	if len(d.DDL()) < 6 {
		t.Fatalf("expected >= 6 DDL statements, got %d", len(d.DDL()))
	}
	rebound := sqlstore.Rebind(d.UpsertDatasetSQL(), d)
	if !strings.Contains(rebound, "$1") || !strings.Contains(rebound, "$7") || strings.Contains(rebound, "?") {
		t.Fatalf("expected $1..$7 placeholders, got: %s", rebound)
	}
	if !d.IsUniqueViolation(&pgconn.PgError{Code: "23505"}) {
		t.Fatalf("expected SQLSTATE 23505 to be recognized as unique violation")
	}
	if d.IsUniqueViolation(&pgconn.PgError{Code: "22P02"}) {
		t.Fatalf("did not expect 22P02 to be unique violation")
	}
}

func TestPostgresLiveContractSuite(t *testing.T) {
	dsn := os.Getenv("FASTYGO_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set FASTYGO_POSTGRES_DSN to run live PostgreSQL contract suite")
	}
	storetest.RunContractSuite(t, func(t *testing.T) ports.Store {
		st, err := postgres.Open(context.Background(), dsn)
		if err != nil {
			t.Fatalf("postgres.Open: %v", err)
		}
		for _, tbl := range []string{"fastygo_jobs", "fastygo_media_blobs", "fastygo_idempotency", "fastygo_tombstones", "fastygo_records", "fastygo_datasets"} {
			_, _ = st.DB().Exec(`TRUNCATE TABLE ` + tbl)
		}
		return st
	})
}
