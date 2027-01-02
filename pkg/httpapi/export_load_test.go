package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/factory"
)

// TestLoadSnapshotExports measures record reads while full snapshot exports run in parallel.
// FASTYGO_LOAD_TEST=1 go test -run TestLoadSnapshotExports -v ./pkg/httpapi
func TestLoadSnapshotExports(t *testing.T) {
	if os.Getenv("FASTYGO_LOAD_TEST") != "1" {
		t.Skip("set FASTYGO_LOAD_TEST=1 to run the snapshot export load test")
	}
	ctx := context.Background()
	dsn := os.Getenv("FASTYGO_LOAD_DSN")
	if dsn == "" {
		dsn = "sqlite://" + filepath.Join(t.TempDir(), "exports.db")
	}
	st, err := factory.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "exp", Name: "exp", EntityModel: json.RawMessage(loadSchema)}); err != nil {
		t.Fatal(err)
	}
	defer st.DeleteDataset(ctx, "exp")
	const seeded = 10_000
	for b := 0; b < seeded; b += 1000 {
		err := svc.Atomic(ports.WithDatasets(ctx, "exp"), func(ctx context.Context) error {
			for i := b; i < b+1000; i++ {
				if _, err := svc.CreateRecord(ctx, admin, "exp", "items", fmt.Sprintf("r%05d", i), map[string]any{"title": "Load", "n": i}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name            string
		limit, exporter int
	}{{"no exports", -1, 0}, {"unlimited", -1, 8}, {"limit 2", 2, 8}, {"limit 1", 1, 8}} {
		srv := httptest.NewServer(testutil.Must(httpapi.NewHandler(svc, httpapi.Config{OfflineMode: true, MaxSnapshotExports: c.limit})))
		client := srv.Client()
		client.Transport.(*http.Transport).MaxIdleConnsPerHost = 16
		get := func(path string) {
			resp, err := client.Get(srv.URL + "/api/v1/datasets/exp/" + path)
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("%s: %d", path, resp.StatusCode)
			}
		}
		var stop atomic.Bool
		var exports atomic.Int64
		var bg sync.WaitGroup
		start := time.Now()
		for range c.exporter {
			bg.Add(1)
			go func() {
				defer bg.Done()
				for !stop.Load() {
					get("snapshot")
					exports.Add(1)
				}
			}()
		}
		if c.exporter > 0 {
			time.Sleep(300 * time.Millisecond)
		}
		const readers = 8
		per := make([][]time.Duration, readers)
		var wg sync.WaitGroup
		rs := time.Now()
		for w := range readers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; time.Since(rs) < 5*time.Second; i++ {
					s := time.Now()
					get(fmt.Sprintf("collections/items/records/r%05d", (w*1000+i)*7%seeded))
					per[w] = append(per[w], time.Since(s))
				}
			}()
		}
		wg.Wait()
		el := time.Since(rs)
		var samples []time.Duration
		for _, p := range per {
			samples = append(samples, p...)
		}
		stop.Store(true)
		bg.Wait()
		total := time.Since(start)
		srv.Close()
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		at := func(p int) time.Duration { return samples[len(samples)*p/100].Round(time.Microsecond) }
		t.Logf("%s: reads %.0f req/s p50=%s p95=%s p99=%s; exports %.1f/s", c.name, float64(len(samples))/el.Seconds(), at(50), at(95), at(99), float64(exports.Load())/total.Seconds())
	}
}
