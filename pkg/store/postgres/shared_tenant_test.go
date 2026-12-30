package postgres_test

import (
	"context"
	"os"
	"testing"

	"github.com/fastygo/server/internal/tenanttest"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/postgres"
)

// TestSharedCollections runs separately in each driver package.
func TestSharedCollections(t *testing.T) {
	dsn := os.Getenv("FASTYGO_TEST_POSTGRES_DSN")
	if dsn == "" || os.Getenv("FASTYGO_TEST_ALLOW_TRUNCATE") != "1" {
		t.Skip("live database is not configured")
	}
	tenanttest.RunSharedCollections(t, func(t *testing.T) ports.Store {
		st, err := postgres.Open(context.Background(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		return st
	})
}
