package sqlite_test

import (
	"context"
	"testing"

	"github.com/fastygo/server/internal/tenanttest"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/sqlite"
)

// TestPIMKeys runs separately in each driver package.
func TestPIMKeys(t *testing.T) {
	tenanttest.RunPIMKeys(t, func(t *testing.T) ports.Store {
		st, err := sqlite.Open(context.Background(), ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		return st
	})
}
