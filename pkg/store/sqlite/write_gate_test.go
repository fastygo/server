package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/fastygo/server/internal/gatetest"
	"github.com/fastygo/server/pkg/store/sqlite"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

func gateSQLite(t *testing.T, opts ...sqlstore.Option) *sqlstore.Store {
	t.Helper()
	st, err := sqlite.OpenWithOptions(context.Background(), filepath.Join(t.TempDir(), "gate.db"), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestSQLiteWriteGateCoverage(t *testing.T) {
	gatetest.RunCoverage(t, gateSQLite)
}

func TestSQLiteWriteGateConcurrency(t *testing.T) {
	gatetest.RunConcurrency(t, gateSQLite)
}
