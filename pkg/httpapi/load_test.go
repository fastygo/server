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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/factory"
)

const loadSchema = `{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"load","collections":[{"name":"items","fields":[{"name":"title","type":"string","required":true},{"name":"group","type":"string"},{"name":"n","type":"integer"}]}]}`

// TestLoadHTTP is opt-in: FASTYGO_LOAD_TEST=1 go test -run TestLoadHTTP -v ./pkg/httpapi
// It measures the authenticated REST API end to end over a real HTTP connection.
// FASTYGO_LOAD_DSN selects another empty database; SQLite is the default.
func TestLoadHTTP(t *testing.T) {
	if os.Getenv("FASTYGO_LOAD_TEST") != "1" {
		t.Skip("set FASTYGO_LOAD_TEST=1 to run the HTTP API load test")
	}
	ctx := context.Background()
	dsn := os.Getenv("FASTYGO_LOAD_DSN")
	if dsn == "" {
		dsn = "sqlite://" + filepath.Join(t.TempDir(), "http.db")
	}
	st, err := factory.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	const datasets, seeded, workers, requests = 8, 10_000, 8, 2000
	var grants []domain.Grant
	for i := range datasets {
		id := fmt.Sprintf("http%d", i)
		if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: id, Name: id, EntityModel: json.RawMessage(loadSchema)}); err != nil {
			t.Fatal(err)
		}
		defer st.DeleteDataset(ctx, id)
		grants = append(grants, domain.Grant{Dataset: id, Role: domain.RoleAdmin})
	}
	if err := svc.EnsureIndex(ctx, admin, "http0", domain.FieldIndex("items", "group")); err != nil {
		t.Fatal(err)
	}
	for b := 0; b < seeded; b += 1000 {
		err := svc.Atomic(ports.WithDatasets(ctx, "http0"), func(ctx context.Context) error {
			for i := b; i < b+1000; i++ {
				if _, err := svc.CreateRecord(ctx, admin, "http0", "items", fmt.Sprintf("r%05d", i), map[string]any{"title": "Load", "group": fmt.Sprintf("g%d", i%100), "n": i}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(testutil.Must(httpapi.NewHandler(svc, httpapi.Config{BearerToken: "load", BearerGrants: grants})))
	defer srv.Close()
	client := srv.Client()
	client.Transport.(*http.Transport).MaxIdleConnsPerHost = workers

	type req struct{ method, path, body string }
	run := func(name string, n int, build func(i int) req) {
		samples := make([]time.Duration, n)
		jobs := make(chan int)
		var wg sync.WaitGroup
		start := time.Now()
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range jobs {
					r := build(i)
					hr, _ := http.NewRequest(r.method, srv.URL+"/api/v1/datasets/"+r.path, strings.NewReader(r.body))
					hr.Header.Set("Authorization", "Bearer load")
					s := time.Now()
					resp, err := client.Do(hr)
					if err != nil {
						t.Error(err)
						continue
					}
					body, _ := io.ReadAll(resp.Body)
					resp.Body.Close()
					samples[i] = time.Since(s)
					if resp.StatusCode >= 300 {
						t.Errorf("%s: %d %s", name, resp.StatusCode, body)
					}
				}
			}()
		}
		for i := range n {
			jobs <- i
		}
		close(jobs)
		wg.Wait()
		el := time.Since(start)
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		at := func(p int) time.Duration { return samples[min(n-1, n*p/100)].Round(time.Microsecond) }
		t.Logf("%s: %.0f req/s p50=%s p95=%s p99=%s", name, float64(n)/el.Seconds(), at(50), at(95), at(99))
	}
	recs := func(ds int) string { return fmt.Sprintf("http%d/collections/items/records", ds) }
	run("GET record", requests, func(i int) req { return req{"GET", fmt.Sprintf("%s/r%05d", recs(0), i*7%seeded), ""} })
	run("GET filtered page", requests, func(i int) req { return req{"GET", fmt.Sprintf("%s?limit=50&filter.group=g%d", recs(0), i%100), ""} })
	run("POST record", requests, func(i int) req {
		return req{"POST", recs(1 + i%(datasets-1)), fmt.Sprintf(`{"id":"w%d","data":{"title":"New","group":"w","n":%d}}`, i, i)}
	})
	run("PATCH record", requests, func(i int) req {
		return req{"PATCH", fmt.Sprintf("%s/w%d", recs(1+i%(datasets-1)), i), `{"version":1,"data":{"title":"Patched"}}`}
	})
	run("GET snapshot", 20, func(int) req { return req{"GET", "http0/snapshot", ""} })
}
