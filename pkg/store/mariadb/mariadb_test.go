package mariadb_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/mariadb"
	"github.com/fastygo/server/pkg/store/storetest"
)

func TestMariaDBDialectContract(t *testing.T) {
	d := mariadb.Dialect{}
	if d.Name() != "mariadb" || d.DriverName() != "mysql" {
		t.Fatalf("unexpected dialect identity: %s/%s", d.Name(), d.DriverName())
	}
	if len(d.DDL()) != 6 {
		t.Fatalf("expected 6 DDL statements, got %d", len(d.DDL()))
	}
	if !strings.Contains(d.UpsertRecordSQL(), "ON DUPLICATE KEY UPDATE") {
		t.Fatalf("expected ON DUPLICATE KEY UPDATE in MariaDB upsert")
	}
	if !d.IsUniqueViolation(&mysql.MySQLError{Number: 1062}) {
		t.Fatalf("expected MySQL error 1062 to be recognized as unique violation")
	}
	if d.IsUniqueViolation(&mysql.MySQLError{Number: 1045}) {
		t.Fatalf("did not expect error 1045 to be unique violation")
	}
	norm := mariadb.NormalizeDSN("mariadb://user:pass@tcp(127.0.0.1:3306)/app")
	if !strings.Contains(norm, "parseTime=true") || !strings.Contains(norm, "charset=utf8mb4") || strings.HasPrefix(norm, "mariadb://") {
		t.Fatalf("unexpected normalized DSN: %s", norm)
	}
}

func TestMariaDBLiveContractSuite(t *testing.T) {
	dsn := os.Getenv("FASTYGO_MARIADB_DSN")
	if dsn == "" {
		t.Skip("set FASTYGO_MARIADB_DSN to run live MariaDB contract suite")
	}
	storetest.RunContractSuite(t, func(t *testing.T) ports.Store {
		st, err := mariadb.Open(context.Background(), dsn)
		if err != nil {
			t.Fatalf("mariadb.Open: %v", err)
		}
		for _, tbl := range []string{"fastygo_jobs", "fastygo_media_blobs", "fastygo_idempotency", "fastygo_tombstones", "fastygo_records", "fastygo_datasets"} {
			_, _ = st.DB().Exec(`TRUNCATE TABLE ` + tbl)
		}
		return st
	})
}
