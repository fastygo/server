package mariadb_test

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/mariadb"
	"github.com/fastygo/server/pkg/store/storetest"
)

func TestMariaDBDialectContractAndUTF8MB4IndexLimits(t *testing.T) {
	d := mariadb.Dialect{}
	if d.Name() != "mariadb" || d.DriverName() != "mysql" || d.Bind(1) != "?" {
		t.Fatalf("unexpected dialect identity: %s/%s/%s", d.Name(), d.DriverName(), d.Bind(1))
	}
	ddl := d.DDL()
	if len(ddl) != 6 {
		t.Fatalf("expected 6 DDL statements, got %d", len(ddl))
	}
	// Verify every composite PRIMARY KEY stays <= 191 chars (<= 764 bytes under utf8mb4).
	colRe := regexp.MustCompile(`(\w+)\s+VARCHAR\((\d+)\)`)
	pkRe := regexp.MustCompile(`PRIMARY KEY \(([^)]+)\)`)
	for _, stmt := range ddl {
		if !strings.Contains(stmt, "CHARSET=utf8mb4") || !strings.Contains(stmt, "ENGINE=InnoDB") {
			t.Fatalf("expected InnoDB + utf8mb4 in DDL: %s", stmt)
		}
		widths := map[string]int{}
		for _, m := range colRe.FindAllStringSubmatch(stmt, -1) {
			n, _ := strconv.Atoi(m[2])
			widths[m[1]] = n
		}
		if pm := pkRe.FindStringSubmatch(stmt); len(pm) == 2 {
			totalChars := 0
			for _, col := range strings.Split(pm[1], ",") {
				totalChars += widths[strings.TrimSpace(col)]
			}
			if totalChars > 191 {
				t.Fatalf("composite PK (%s) exceeds 191 utf8mb4 chars (%d > 191)", pm[1], totalChars)
			}
		}
	}

	if !strings.Contains(d.UpsertDatasetSQL(), "ON DUPLICATE KEY UPDATE") ||
		!strings.Contains(d.UpsertRecordSQL(), "ON DUPLICATE KEY UPDATE") ||
		!strings.Contains(d.UpsertTombstoneSQL(), "ON DUPLICATE KEY UPDATE") ||
		!strings.Contains(d.InsertIdempotencyIgnoreSQL(), "INSERT IGNORE") ||
		!strings.Contains(d.UpsertMediaBlobSQL(), "INSERT IGNORE") {
		t.Fatalf("unexpected MariaDB upsert/insert SQL")
	}
	if !d.IsUniqueViolation(&mysql.MySQLError{Number: 1062}) || d.IsUniqueViolation(&mysql.MySQLError{Number: 1045}) || d.IsUniqueViolation(nil) {
		t.Fatalf("unexpected MariaDB IsUniqueViolation behavior")
	}

	norm := mariadb.NormalizeDSN("mariadb://user:pass@tcp(127.0.0.1:3306)/app")
	if !strings.Contains(norm, "parseTime=true") || !strings.Contains(norm, "charset=utf8mb4") || strings.HasPrefix(norm, "mariadb://") {
		t.Fatalf("unexpected normalized DSN: %s", norm)
	}
	norm2 := mariadb.NormalizeDSN("mysql://user:pass@tcp(127.0.0.1:3306)/app?timeout=5s")
	if !strings.Contains(norm2, "&parseTime=true&charset=utf8mb4") {
		t.Fatalf("unexpected normalized DSN with existing query: %s", norm2)
	}
}

func TestMariaDBLiveContractSuite(t *testing.T) {
	dsn := os.Getenv("FASTYGO_TEST_MARIADB_DSN")
	if dsn == "" || os.Getenv("FASTYGO_TEST_ALLOW_TRUNCATE") != "1" {
		t.Skip("set FASTYGO_TEST_MARIADB_DSN and FASTYGO_TEST_ALLOW_TRUNCATE=1 to run destructive live MariaDB contract suite")
	}
	storetest.RunContractSuite(t, func(t *testing.T) ports.Store {
		st, err := mariadb.Open(context.Background(), dsn)
		if err != nil {
			t.Fatalf("mariadb.Open: %v", err)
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
	dsn := os.Getenv("FASTYGO_TEST_MARIADB_DSN")
	if dsn == "" || os.Getenv("FASTYGO_TEST_ALLOW_TRUNCATE") != "1" {
		t.Skip("set FASTYGO_TEST_MARIADB_DSN and FASTYGO_TEST_ALLOW_TRUNCATE=1 to run destructive live concurrency tests")
	}
	a, err := mariadb.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, tbl := range []string{"fastygo_jobs", "fastygo_media_blobs", "fastygo_idempotency", "fastygo_tombstones", "fastygo_records", "fastygo_datasets", "fastygo_index_defs", "fastygo_index_entries", "fastygo_job_state", "fastygo_sync_conflicts", "fastygo_record_ancestry"} {
		if _, err := a.DB().Exec(`TRUNCATE TABLE ` + tbl); err != nil {
			t.Fatalf("truncate %s: %v", tbl, err)
		}
	}
	b, err := mariadb.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	storetest.RunConcurrencySuite(t, a, b)
	storetest.RunNonBlockingSuite(t, a, b)
}
