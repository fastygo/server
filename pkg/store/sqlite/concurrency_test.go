package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/sqlite"
	"github.com/fastygo/server/pkg/store/storetest"
)

func TestConcurrency(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.db")
	a, err := sqlite.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := sqlite.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	storetest.RunConcurrencySuite(t, a, b)
	m := memory.NewStore()
	storetest.RunConcurrencySuite(t, m, m)
}
