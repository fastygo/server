package factory_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/factory"
)

// TestLoad100k is opt-in: FASTYGO_LOAD_TEST=1 go test -run TestLoad100k -v ./pkg/store/factory
// FASTYGO_LOAD_DSN selects another empty database; SQLite is the default.
func TestLoad100k(t *testing.T) {
	if os.Getenv("FASTYGO_LOAD_TEST") != "1" {
		t.Skip("set FASTYGO_LOAD_TEST=1 to run the 100,000 record load test")
	}
	ctx := context.Background()
	dsn := os.Getenv("FASTYGO_LOAD_DSN")
	if dsn == "" {
		dsn = "sqlite://" + filepath.Join(t.TempDir(), "load.db")
	}
	st, err := factory.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const total = 100_000
	if err := st.SaveDataset(ctx, domain.Dataset{ID: "load", Name: "load"}); err != nil {
		t.Fatal(err)
	}
	defer st.DeleteDataset(ctx, "load")
	is, qs, tx := st.(ports.IndexStore), st.(ports.QueryStore), st.(ports.Transactor)
	spec := domain.FieldIndex("items", "key")
	spec.Unique = true
	if err := is.EnsureIndex(ctx, "load", spec); err != nil {
		t.Fatal(err)
	}
	if err := is.EnsureIndex(ctx, "load", domain.FieldIndex("items", "group")); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for batch := 0; batch < total; batch += 1000 {
		err := tx.WithinTx(ctx, func(ctx context.Context) error {
			for i := batch; i < batch+1000; i++ {
				if _, err := st.CreateRecord(ctx, domain.Record{ID: fmt.Sprintf("r%06d", i), DatasetID: "load", Collection: "items",
					Data: map[string]any{"key": fmt.Sprintf("k%d", i), "group": fmt.Sprintf("g%d", i%1000), "title": "Load test record"}}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(start)
	t.Logf("insert %d records: %s (%.0f/s)", total, elapsed.Round(time.Millisecond), total/elapsed.Seconds())

	measure := func(name string, fn func(i int) error) {
		samples := make([]time.Duration, 200)
		for i := range samples {
			s := time.Now()
			if err := fn(i); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			samples[i] = time.Since(s)
		}
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		t.Logf("%s: p50=%s p95=%s", name, samples[100], samples[190])
	}
	measure("get by id", func(i int) error {
		_, err := st.GetRecord(ctx, "load", "items", fmt.Sprintf("r%06d", i*499))
		return err
	})
	measure("indexed lookup", func(i int) error {
		key, _ := spec.LookupKey(fmt.Sprintf("k%d", i*499))
		rows, err := is.LookupIndex(ctx, "load", "items", spec.Name, key)
		if err == nil && len(rows) != 1 {
			err = fmt.Errorf("got %d rows", len(rows))
		}
		return err
	})
	measure("indexed filter page", func(i int) error {
		page, err := qs.QueryRecords(ctx, "load", "items", domain.Query{Filter: map[string]string{"group": fmt.Sprintf("g%d", i)}, Limit: 50})
		if err == nil && len(page.Records) != 50 {
			err = fmt.Errorf("got %d rows", len(page.Records))
		}
		return err
	})
	cursor := ""
	measure("sequential page", func(int) error {
		page, err := qs.QueryRecords(ctx, "load", "items", domain.Query{Limit: 100, Cursor: cursor})
		cursor = page.NextCursor
		return err
	})
	measure("single write", func(i int) error {
		_, err := st.CreateRecord(ctx, domain.Record{ID: fmt.Sprintf("w%06d", i), DatasetID: "load", Collection: "items",
			Data: map[string]any{"key": fmt.Sprintf("w%d", i), "group": "w"}})
		return err
	})
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("heap in use: %.1f MiB", float64(ms.HeapInuse)/(1<<20))
}
