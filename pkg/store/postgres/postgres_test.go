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

func TestPostgresDialectContractAndPlaceholders(t *testing.T) {
	d := postgres.Dialect{}
	if d.Name() != "postgres" || d.DriverName() != "pgx" || d.Bind(3) != "$3" {
		t.Fatalf("unexpected dialect identity: %s/%s", d.Name(), d.DriverName())
	}
	ddl := strings.Join(d.DDL(), "\n")
	if !strings.Contains(ddl, "JSONB") || !strings.Contains(ddl, "BYTEA") || !strings.Contains(ddl, "BIGSERIAL") {
		t.Fatalf("expected JSONB, BYTEA, BIGSERIAL in PostgreSQL DDL")
	}
	for _, stmt := range []string{
		d.UpsertDatasetSQL(),
		d.UpsertRecordSQL(),
		d.UpsertTombstoneSQL(),
		d.InsertIdempotencyIgnoreSQL(),
		d.UpsertMediaBlobSQL(),
	} {
		rebound := sqlstore.Rebind(stmt, d)
		if !strings.Contains(rebound, "$1") || strings.Contains(rebound, "?") {
			t.Fatalf("expected $N placeholders after Rebind, got: %s", rebound)
		}
	}
	if !d.IsUniqueViolation(&pgconn.PgError{Code: "23505"}) || d.IsUniqueViolation(&pgconn.PgError{Code: "22P02"}) || d.IsUniqueViolation(nil) {
		t.Fatalf("unexpected PostgreSQL IsUniqueViolation behavior")
	}
}

func TestPostgresLiveContractSuite(t *testing.T) {
	dsn := os.Getenv("FASTYGO_TEST_POSTGRES_DSN")
	if dsn == "" || os.Getenv("FASTYGO_TEST_ALLOW_TRUNCATE") != "1" {
		t.Skip("set FASTYGO_TEST_POSTGRES_DSN and FASTYGO_TEST_ALLOW_TRUNCATE=1 to run destructive live PostgreSQL contract suite")
	}
	storetest.RunContractSuite(t, func(t *testing.T) ports.Store {
		st, err := postgres.Open(context.Background(), dsn)
		if err != nil {
			t.Fatalf("postgres.Open: %v", err)
		}
		for _, tbl := range []string{"fastygo_jobs", "fastygo_media_blobs", "fastygo_idempotency", "fastygo_tombstones", "fastygo_records", "fastygo_datasets", "fastygo_index_defs", "fastygo_index_entries", "fastygo_job_state", "fastygo_sync_conflicts", "fastygo_record_ancestry"} {
			if _, err := st.DB().Exec(`TRUNCATE TABLE ` + tbl); err != nil {
				t.Fatalf("truncate %s: %v", tbl, err)
			}
		}
		return st
	})
}

func TestLiveConcurrency(t *testing.T) {
	dsn := os.Getenv("FASTYGO_TEST_POSTGRES_DSN")
	if dsn == "" || os.Getenv("FASTYGO_TEST_ALLOW_TRUNCATE") != "1" {
		t.Skip("set FASTYGO_TEST_POSTGRES_DSN and FASTYGO_TEST_ALLOW_TRUNCATE=1 to run destructive live concurrency tests")
	}
	a, err := postgres.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, tbl := range []string{"fastygo_jobs", "fastygo_media_blobs", "fastygo_idempotency", "fastygo_tombstones", "fastygo_records", "fastygo_datasets", "fastygo_index_defs", "fastygo_index_entries", "fastygo_job_state", "fastygo_sync_conflicts", "fastygo_record_ancestry"} {
		if _, err := a.DB().Exec(`TRUNCATE TABLE ` + tbl); err != nil {
			t.Fatalf("truncate %s: %v", tbl, err)
		}
	}
	b, err := postgres.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	storetest.RunConcurrencySuite(t, a, b)
	storetest.RunNonBlockingSuite(t, a, b)
}
