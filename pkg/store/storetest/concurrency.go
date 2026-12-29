package storetest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

// RunConcurrencySuite exercises two independent handles on the same database.
func RunConcurrencySuite(t *testing.T, a, b ports.Store) {
	t.Helper()
	ctx := context.Background()
	handles := []ports.Store{a, b}
	must(t, a.SaveDataset(ctx, domain.Dataset{ID: "conc", Name: "conc", EntityFingerprint: "3:abcdef1234567890"}))
	parallel := func(n int, fn func(i int, st ports.Store)) {
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				fn(i, handles[i%2])
			}()
		}
		wg.Wait()
	}

	// Distinct writers get distinct revisions.
	revs := sync.Map{}
	parallel(16, func(i int, st ports.Store) {
		r, err := st.CreateRecord(ctx, domain.Record{ID: fmt.Sprintf("r%02d", i), DatasetID: "conc", Collection: "c", Data: map[string]any{"n": 0}})
		if err != nil {
			t.Error(err)
			return
		}
		if _, dup := revs.LoadOrStore(r.Revision, true); dup {
			t.Errorf("duplicate revision %d", r.Revision)
		}
	})

	// Only one of many concurrent updates of the same version wins.
	var wins atomic.Int32
	parallel(8, func(i int, st ports.Store) {
		_, err := st.UpdateRecord(ctx, domain.Record{ID: "r00", DatasetID: "conc", Collection: "c", Version: 1, Data: map[string]any{"n": i}}, 1)
		if err == nil {
			wins.Add(1)
		} else if !errors.Is(err, domain.ErrVersionConflict) {
			t.Error(err)
		}
	})
	if wins.Load() != 1 {
		t.Fatalf("update winners: %d", wins.Load())
	}

	// Read-modify-write transactions lose no increments.
	parallel(12, func(_ int, st ports.Store) {
		err := st.(ports.Transactor).WithinTx(ctx, func(ctx context.Context) error {
			r, err := st.GetRecord(ctx, "conc", "c", "r01")
			if err != nil {
				return err
			}
			v, _ := domain.IndexValue(r.Data["n"])
			var n int
			fmt.Sscan(v, &n)
			r.Data["n"] = n + 1
			_, err = st.UpdateRecord(ctx, r, r.Version)
			return err
		})
		if err != nil {
			t.Error(err)
		}
	})
	r, err := b.GetRecord(ctx, "conc", "c", "r01")
	must(t, err)
	if v, _ := domain.IndexValue(r.Data["n"]); v != "12" {
		t.Fatalf("lost updates: %s", v)
	}

	// Unique indexes hold under contention.
	must(t, a.(ports.IndexStore).EnsureIndex(ctx, "conc", domain.IndexSpec{Name: "u", Collection: "u", Fields: []string{"k"}, Unique: true}))
	wins.Store(0)
	parallel(8, func(i int, st ports.Store) {
		_, err := st.CreateRecord(ctx, domain.Record{ID: fmt.Sprint(i), DatasetID: "conc", Collection: "u", Data: map[string]any{"k": "same"}})
		if err == nil {
			wins.Add(1)
		} else if !errors.Is(err, domain.ErrDuplicate) {
			t.Error(err)
		}
	})
	if wins.Load() != 1 {
		t.Fatalf("unique winners: %d", wins.Load())
	}

	// Competing consumers never claim the same job.
	for i := range 20 {
		must(t, a.Enqueue(ctx, domain.Job{ID: fmt.Sprint(i), DatasetID: "conc", Topic: "t"}))
	}
	seen := sync.Map{}
	var total atomic.Int32
	parallel(6, func(_ int, st ports.Store) {
		q := st.(ports.LeasedQueue)
		for {
			job, ok, err := q.Claim(ctx, ports.ClaimOptions{Now: time.Now(), Lease: time.Minute})
			if err != nil {
				t.Error(err)
				return
			}
			if !ok {
				return
			}
			if _, dup := seen.LoadOrStore(job.ID, true); dup {
				t.Errorf("job %s claimed twice", job.ID)
			}
			total.Add(1)
			if err := q.Ack(ctx, job); err != nil {
				t.Error(err)
			}
		}
	})
	if total.Load() != 20 || a.Len() != 0 {
		t.Fatalf("claimed %d, left %d", total.Load(), a.Len())
	}

	runScopedConcurrency(t, a, b, parallel)
	runExportConsistency(t, a, b)

	// Identifier limits shared by every driver.
	long := strings.Repeat("x", 63)
	_, err = a.CreateRecord(ctx, domain.Record{ID: long, DatasetID: "conc", Collection: strings.Repeat("c", 64), Data: map[string]any{}})
	must(t, err)
	_, _, err = a.RecordIdempotency(ctx, "conc", strings.Repeat("k", 127), long)
	must(t, err)
	_, err = a.DeleteRecord(ctx, "conc", strings.Repeat("c", 64), long)
	must(t, err)
}
