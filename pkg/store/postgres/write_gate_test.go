package postgres_test

import (
	"context"
	"testing"

	"github.com/fastygo/server/internal/gatetest"
	"github.com/fastygo/server/pkg/store/postgres"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

func gatePostgres(t *testing.T, opts ...sqlstore.Option) *sqlstore.Store {
	t.Helper()
	st, err := postgres.OpenWithPoolOptions(context.Background(), isolatedPostgres(t), sqlstore.DefaultPoolConfig(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestPostgresWriteGateCoverage(t *testing.T) {
	gatetest.RunCoverage(t, gatePostgres)
}

func TestPostgresWriteGateConcurrency(t *testing.T) {
	gatetest.RunConcurrency(t, gatePostgres)
}
