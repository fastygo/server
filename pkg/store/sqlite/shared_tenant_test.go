package sqlite_test

import (
	"context"
	"testing"

	"github.com/fastygo/server/internal/tenanttest"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/sqlite"
)

// TestSharedCollections runs separately in each driver package.
func TestSharedCollections(t *testing.T) {
	tenanttest.RunSharedCollections(t, func(t *testing.T) ports.Store {
		st, err := sqlite.Open(context.Background(), ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		return st
	})
}
