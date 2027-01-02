package gatetest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

const waitLimit = 10 * time.Second

func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(waitLimit):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// RunConcurrency tests pausing, nested writes, rollback, and panics.
func RunConcurrency(t *testing.T, open Open) {
	ctx := context.Background()

	t.Run("pause drains nested writes and resumes waiters", func(t *testing.T) {
		durations := make(chan time.Duration, 4)
		pg := sqlstore.NewPauseGate(waitLimit, sqlstore.WithPauseObserver(func(d time.Duration) { durations <- d }))
		var entries atomic.Int32
		counting := gateFunc(func(c context.Context) (func(), error) {
			entries.Add(1)
			return pg.Enter(c)
		})
		st := open(t, sqlstore.WithWriteGate(counting))
		must(t, st.SaveDataset(ctx, domain.Dataset{ID: "ds", Name: "ds"}))

		started := make(chan struct{})
		finish := make(chan struct{})
		done := make(chan error, 1)
		before := entries.Load()
		go func() {
			done <- st.WithinTx(ctx, func(tx context.Context) error {
				if _, err := st.CreateRecord(tx, rec("one")); err != nil {
					close(started)
					return err
				}
				close(started)
				<-finish
				if err := st.SaveDataset(tx, domain.Dataset{ID: "ds", Name: "nested"}); err != nil {
					return err
				}
				if _, err := st.CreateRecord(ports.WithDatasets(tx, "ds"), rec("two")); err != nil {
					return err
				}
				if _, _, err := st.RecordIdempotency(tx, "ds", "nested", "one"); err != nil {
					return err
				}
				if _, err := st.PutBlob(tx, []byte("nested")); err != nil {
					return err
				}
				if err := st.Enqueue(tx, domain.Job{ID: "job", DatasetID: "ds", Topic: "topic", Payload: []byte("{}")}); err != nil {
					return err
				}
				_, err := st.DeleteRecord(tx, "ds", "items", "two")
				return err
			})
		}()
		receive(t, started, "transaction start")

		paused := make(chan func(), 1)
		pauseErr := make(chan error, 1)
		go func() {
			resume, err := pg.Pause(ctx)
			if err != nil {
				pauseErr <- err
				return
			}
			paused <- resume
		}()
		select {
		case resume := <-paused:
			resume()
			t.Fatal("Pause returned before the in-flight write finished")
		case err := <-pauseErr:
			t.Fatal(err)
		case err := <-done:
			t.Fatalf("transaction ended early: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		close(finish)
		must(t, receive(t, done, "transaction commit"))
		var resume func()
		select {
		case resume = <-paused:
		case err := <-pauseErr:
			t.Fatal(err)
		case <-time.After(waitLimit):
			t.Fatal("Pause did not finish after the in-flight write committed")
		}
		defer resume()
		if got := entries.Load() - before; got != 1 {
			t.Fatalf("nested transaction entered gate %d times, want 1", got)
		}
		if _, err := st.GetRecord(ctx, "ds", "items", "one"); err != nil {
			t.Fatalf("committed write not visible after Pause: %v", err)
		}

		waiting := make(chan error, 8)
		const waiters = 5
		for i := 0; i < waiters; i++ {
			go func(i int) {
				_, err := st.CreateRecord(ctx, rec(fmt.Sprintf("waiter-%d", i)))
				waiting <- err
			}(i)
		}
		select {
		case err := <-waiting:
			t.Fatalf("write finished during pause: %v", err)
		case <-time.After(30 * time.Millisecond):
		}
		_, err := st.ListRecords(ctx, "ds", "items")
		must(t, err)
		_, err = st.ExportSnapshot(ctx, "ds", 0)
		must(t, err)

		cctx, cancel := context.WithCancel(ctx)
		cancelDone := make(chan error, 1)
		go func() {
			_, _, err := st.RecordIdempotency(cctx, "ds", "cancel", "one")
			cancelDone <- err
		}()
		cancel()
		if err := receive(t, cancelDone, "canceled waiter"); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled waiter: %v", err)
		}

		resume()
		resume()
		for i := 0; i < waiters; i++ {
			must(t, receive(t, waiting, "resumed waiter"))
		}
		d := receive(t, durations, "pause duration")
		if d <= 0 || pg.LastPauseDuration() != d {
			t.Fatalf("pause duration %v, last %v", d, pg.LastPauseDuration())
		}
	})

	t.Run("waiting write times out", func(t *testing.T) {
		const maxWait = 80 * time.Millisecond
		pg := sqlstore.NewPauseGate(maxWait)
		st := open(t, sqlstore.WithWriteGate(pg))
		must(t, st.SaveDataset(ctx, domain.Dataset{ID: "ds", Name: "ds"}))
		resume, err := pg.Pause(ctx)
		must(t, err)
		defer resume()

		start := time.Now()
		_, err = st.CreateRecord(ctx, rec("timeout"))
		if !errors.Is(err, sqlstore.ErrWriteGateTimeout) {
			t.Fatalf("got %v, want ErrWriteGateTimeout", err)
		}
		if time.Since(start) < maxWait {
			t.Fatal("write returned before maxWait")
		}
		if got := st.DB().Stats().InUse; got != 0 {
			t.Fatalf("%d connections in use while paused", got)
		}
		dctx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
		defer cancel()
		_, err = st.CreateRecord(dctx, rec("deadline"))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline: %v", err)
		}
		_, err = st.ListRecords(ctx, "ds", "items")
		must(t, err)
		resume()
		_, err = st.CreateRecord(ctx, rec("after"))
		must(t, err)
	})

	t.Run("rollback and panic release after ending transaction", func(t *testing.T) {
		g := &recorder{}
		st := open(t, sqlstore.WithWriteGate(g))
		g.st = st
		must(t, st.SaveDataset(ctx, domain.Dataset{ID: "ds", Name: "ds"}))

		failure := errors.New("rollback")
		err := st.WithinTx(ctx, func(tx context.Context) error {
			if _, err := st.CreateRecord(tx, rec("rollback")); err != nil {
				return err
			}
			return failure
		})
		if !errors.Is(err, failure) {
			t.Fatal(err)
		}
		g.check(t)

		func() {
			defer func() {
				if recover() == nil {
					t.Error("expected panic")
				}
			}()
			_ = st.WithinTx(ctx, func(tx context.Context) error {
				if _, err := st.CreateRecord(tx, rec("panic")); err != nil {
					t.Error(err)
				}
				panic("boom")
			})
		}()
		g.check(t)
		for _, id := range []string{"rollback", "panic"} {
			if _, err := st.GetRecord(ctx, "ds", "items", id); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("%s: got %v, want not found", id, err)
			}
		}
		if g.released != 4 {
			t.Fatalf("released %d times, want 4", g.released)
		}
	})

	t.Run("parallel writes are consistent across pauses", func(t *testing.T) {
		pg := sqlstore.NewPauseGate(waitLimit)
		st := open(t, sqlstore.WithWriteGate(pg))
		must(t, st.SaveDataset(ctx, domain.Dataset{ID: "ds", Name: "ds"}))

		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for i := 0; i < 10; i++ {
					id := fmt.Sprintf("w%d-%d", w, i)
					err := st.WithinTx(ctx, func(tx context.Context) error {
						if _, err := st.CreateRecord(tx, rec(id+"-a")); err != nil {
							return err
						}
						_, err := st.CreateRecord(tx, rec(id+"-b"))
						return err
					})
					if err != nil {
						errs <- err
						return
					}
				}
			}(w)
		}
		for i := 0; i < 10; i++ {
			resume, err := pg.Pause(ctx)
			must(t, err)
			first, err := st.ListRecords(ctx, "ds", "items")
			if err != nil {
				resume()
				t.Fatal(err)
			}
			second, err := st.ListRecords(ctx, "ds", "items")
			resume()
			must(t, err)
			if len(first) != len(second) || len(first)%2 != 0 {
				t.Fatalf("inconsistent state during pause: %d then %d records", len(first), len(second))
			}
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		all, err := st.ListRecords(ctx, "ds", "items")
		must(t, err)
		if len(all) != 80 {
			t.Fatalf("got %d records, want 80", len(all))
		}
	})
}

type gateFunc func(context.Context) (func(), error)

func (f gateFunc) Enter(ctx context.Context) (func(), error) { return f(ctx) }
