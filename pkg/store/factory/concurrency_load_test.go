package factory_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/factory"
)

// TestLoadConcurrentDatasets is opt-in: FASTYGO_LOAD_TEST=1 go test -run TestLoadConcurrentDatasets -v ./pkg/store/factory
// It measures write throughput when eight datasets are written in parallel.
func TestLoadConcurrentDatasets(t *testing.T) {
	if os.Getenv("FASTYGO_LOAD_TEST") != "1" {
		t.Skip("set FASTYGO_LOAD_TEST=1 to run the concurrent dataset load test")
	}
	ctx := context.Background()
	dsn := os.Getenv("FASTYGO_LOAD_DSN")
	if dsn == "" {
		dsn = "sqlite://" + filepath.Join(t.TempDir(), "conc.db")
	}
	st, err := factory.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const datasets, perDataset = 8, 200
	ids := make([]string, datasets)
	for i := range ids {
		ids[i] = fmt.Sprintf("conc%d", i)
		if err := st.SaveDataset(ctx, domain.Dataset{ID: ids[i], Name: ids[i]}); err != nil {
			t.Fatal(err)
		}
		defer st.DeleteDataset(ctx, ids[i])
	}
	run := func(name string, write func(ds, id string) error) {
		var failed atomic.Int32
		start := time.Now()
		var wg sync.WaitGroup
		for _, ds := range ids {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range perDataset {
					if err := write(ds, fmt.Sprintf("%s%d", name, i)); err != nil {
						failed.Add(1)
						t.Error(err)
						return
					}
				}
			}()
		}
		wg.Wait()
		el := time.Since(start)
		t.Logf("%s: %d writes across %d datasets in %s (%.0f/s)", name, datasets*perDataset, datasets, el.Round(time.Millisecond), float64(datasets*perDataset)/el.Seconds())
	}
	create := func(ctx context.Context, ds, id string) error {
		_, err := st.CreateRecord(ctx, domain.Record{ID: id, DatasetID: ds, Collection: "items", Data: map[string]any{"title": "x"}})
		return err
	}
	run("single", func(ds, id string) error { return create(ctx, ds, id) })
	run("unit", func(ds, id string) error {
		return st.(ports.Transactor).WithinTx(ports.WithDatasets(ctx, ds), func(ctx context.Context) error {
			if _, err := st.ListRecords(ctx, ds, "items"); err != nil {
				return err
			}
			return create(ctx, ds, id)
		})
	})
}
