package storetest

import (
	"context"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

// whileWriterHeld runs fn while handle a holds the global writer lock.
func whileWriterHeld(t *testing.T, a ports.Store, name string, fn func(ctx context.Context) error) {
	t.Helper()
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- a.(ports.Transactor).WithinTx(context.Background(), func(context.Context) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := fn(ctx)
	cancel()
	close(release)
	must(t, <-done)
	if err != nil {
		t.Fatalf("%s blocked by the writer lock: %v", name, err)
	}
}

// RunNonBlockingSuite checks that queue claims ignore the writer lock.
// It needs a database with row-level locking.
func RunNonBlockingSuite(t *testing.T, a, b ports.Store) {
	t.Helper()
	ctx := context.Background()
	must(t, a.Enqueue(ctx, domain.Job{ID: "nb1", DatasetID: "nb", Topic: "nb"}))
	must(t, a.Enqueue(ctx, domain.Job{ID: "nb2", DatasetID: "nb", Topic: "nb"}))
	q := b.(ports.LeasedQueue)
	whileWriterHeld(t, a, "job claim", func(ctx context.Context) error {
		job, ok, err := q.Claim(ctx, ports.ClaimOptions{Now: time.Now(), Lease: time.Minute, MaxAttempts: 3, Topics: []string{"nb"}})
		if err != nil || !ok {
			t.Errorf("claim: %v %v", ok, err)
			return err
		}
		if _, err := q.Retry(ctx, job, ports.RetryOptions{Now: time.Now(), MaxAttempts: 1, Error: "x"}); err != nil {
			return err
		}
		if err := q.Requeue(ctx, "nb", job.ID); err != nil {
			return err
		}
		job, _, err = q.Claim(ctx, ports.ClaimOptions{Now: time.Now(), Lease: time.Minute, Topics: []string{"nb"}})
		if err != nil {
			return err
		}
		if err := q.Ack(ctx, job); err != nil {
			return err
		}
		_, _, err = q.Dequeue(ctx)
		return err
	})
}
