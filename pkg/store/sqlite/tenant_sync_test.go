package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/fastygo/server/internal/tenanttest"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestTenantSync(t *testing.T) {
	dir := t.TempDir()
	tenanttest.RunTenantSync(t, func(t *testing.T) ports.Store {
		st, err := sqlite.Open(context.Background(), filepath.Join(dir, "sync.db"))
		if err != nil {
			t.Fatal(err)
		}
		return st
	})
}
