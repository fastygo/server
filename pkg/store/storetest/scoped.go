package storetest

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func runScopedConcurrency(t *testing.T, a, b ports.Store, parallel func(int, func(int, ports.Store))) {
	ctx := context.Background()
	ids := []string{"scope_a", "scope_b", "scope_c"}
	for _, id := range ids {
		must(t, a.SaveDataset(ctx, domain.Dataset{ID: id, Name: id}))
		_, err := a.CreateRecord(ctx, domain.Record{ID: "n", DatasetID: id, Collection: "c", Data: map[string]any{"n": 0}})
		must(t, err)
	}
	bump := func(ctx context.Context, st ports.Store, id string) error {
		r, err := st.GetRecord(ctx, id, "c", "n")
		if err != nil {
			return err
		}
		v, _ := domain.IndexValue(r.Data["n"])
		var n int
		fmt.Sscan(v, &n)
		r.Data["n"] = n + 1
		_, err = st.UpdateRecord(ctx, r, r.Version)
		return err
	}
	// Scoped, multi-dataset, and unscoped transactions serialize per dataset without deadlocks.
	parallel(24, func(i int, st ports.Store) {
		tx := st.(ports.Transactor)
		var err error
		switch i % 3 {
		case 0:
			err = tx.WithinTx(ports.WithDatasets(ctx, "scope_a"), func(ctx context.Context) error { return bump(ctx, st, "scope_a") })
		case 1:
			order := []string{"scope_b", "scope_a"}
			if i%2 == 0 {
				order = []string{"scope_a", "scope_b"}
			}
			err = tx.WithinTx(ports.WithDatasets(ctx, order...), func(ctx context.Context) error {
				for _, id := range order {
					if err := bump(ctx, st, id); err != nil {
						return err
					}
				}
				return nil
			})
		default:
			err = tx.WithinTx(ctx, func(ctx context.Context) error { return bump(ctx, st, "scope_a") })
		}
		if err != nil {
			t.Error(err)
		}
	})
	for id, want := range map[string]string{"scope_a": "24", "scope_b": "8"} {
		r, err := b.GetRecord(ctx, id, "c", "n")
		must(t, err)
		if v, _ := domain.IndexValue(r.Data["n"]); v != want {
			t.Fatalf("%s: got %s want %s", id, v, want)
		}
	}
	// Concurrent enqueues on different datasets keep their own state.
	parallel(16, func(i int, st ports.Store) {
		id := fmt.Sprintf("j%02d", i)
		if err := st.Enqueue(ctx, domain.Job{ID: id, DatasetID: ids[i%3], Topic: "scoped", IdempotencyKey: id}); err != nil {
			t.Error(err)
		}
	})
	q := a.(ports.LeasedQueue)
	count := 0
	for {
		job, ok, err := q.Claim(ctx, ports.ClaimOptions{Now: time.Now(), Lease: time.Minute, Topics: []string{"scoped"}})
		must(t, err)
		if !ok {
			break
		}
		if job.IdempotencyKey != job.ID {
			t.Fatalf("job state mixed up: %+v", job)
		}
		must(t, q.Ack(ctx, job))
		count++
	}
	if count != 16 {
		t.Fatalf("claimed %d jobs", count)
	}
}

// runExportConsistency checks that exports taken during writes match their revision.
func runExportConsistency(t *testing.T, a, b ports.Store) {
	ctx := context.Background()
	must(t, a.SaveDataset(ctx, domain.Dataset{ID: "export", Name: "export", EntityFingerprint: "3:abcdef1234567890"}))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 30 {
			if _, err := a.CreateRecord(ctx, domain.Record{ID: fmt.Sprint(i), DatasetID: "export", Collection: "c", Data: map[string]any{}}); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for range 20 {
		snap, err := b.ExportSnapshot(ctx, "export", 0)
		must(t, err)
		if int64(len(snap.Collections["c"])) != snap.Revision {
			t.Errorf("inconsistent export: revision %d with %d records", snap.Revision, len(snap.Collections["c"]))
			break
		}
	}
	wg.Wait()
}
