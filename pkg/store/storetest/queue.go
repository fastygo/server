package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func runQueueSuite(t *testing.T, newStore Factory) {
	t.Run("LeasedQueue", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()
		q, ok := st.(ports.LeasedQueue)
		if !ok {
			t.Fatal("store does not implement LeasedQueue")
		}
		job := domain.Job{ID: "e1", DatasetID: "q", Topic: "evt", Payload: json.RawMessage(`{}`), IdempotencyKey: "k1"}
		must(t, q.Enqueue(ctx, job))
		job.ID = "e2"
		must(t, q.Enqueue(ctx, job))
		must(t, q.Enqueue(ctx, domain.Job{ID: "o1", DatasetID: "q", Topic: "other"}))
		if q.Len() != 2 {
			t.Fatalf("idempotent enqueue: %d", q.Len())
		}
		now := time.Now()
		opts := ports.ClaimOptions{Now: now, Lease: time.Minute, MaxAttempts: 2, Topics: []string{"evt"}}
		first, ok, err := q.Claim(ctx, opts)
		if err != nil || !ok || first.ID != "e1" || first.Attempts != 1 || first.IdempotencyKey != "k1" {
			t.Fatalf("claim: %+v %v %v", first, ok, err)
		}
		if _, ok, _ := q.Claim(ctx, opts); ok {
			t.Fatal("leased job claimed twice")
		}
		opts.Now = now.Add(2 * time.Minute)
		second, ok, err := q.Claim(ctx, opts)
		if err != nil || !ok || second.Attempts != 2 {
			t.Fatalf("reclaim: %+v %v %v", second, ok, err)
		}
		if err := q.Ack(ctx, first); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale ack: %v", err)
		}
		if err := q.Ack(ctx, domain.Job{}); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("unleased ack: %v", err)
		}
		dead, err := q.Retry(ctx, second, ports.RetryOptions{Now: opts.Now, Delay: time.Second, MaxAttempts: 2, Error: "boom"})
		if err != nil || !dead {
			t.Fatalf("retry: %v %v", dead, err)
		}
		if _, err := q.Retry(ctx, second, ports.RetryOptions{}); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale retry: %v", err)
		}
		dl, err := q.DeadLetters(ctx)
		if err != nil || len(dl) != 1 || dl[0].LastError != "boom" || !dl[0].Dead {
			t.Fatalf("dead letters: %+v %v", dl, err)
		}
		must(t, q.Requeue(ctx, "q", "e1"))
		if err := q.Requeue(ctx, "q", "e1"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("requeue twice: %v", err)
		}
		third, ok, _ := q.Claim(ctx, opts)
		if !ok || third.Attempts != 1 {
			t.Fatalf("after requeue: %+v", third)
		}
		dead, err = q.Retry(ctx, third, ports.RetryOptions{Now: opts.Now, Delay: time.Minute, MaxAttempts: 2, Error: "again"})
		if err != nil || dead {
			t.Fatalf("backoff retry: %v %v", dead, err)
		}
		if _, ok, _ := q.Claim(ctx, opts); ok {
			t.Fatal("claimed during backoff")
		}
		opts.Now = opts.Now.Add(2 * time.Minute)
		fourth, ok, _ := q.Claim(ctx, opts)
		if !ok {
			t.Fatal("expected retry")
		}
		opts.Now = opts.Now.Add(2 * time.Minute)
		if _, ok, _ := q.Claim(ctx, opts); ok {
			t.Fatal("exhausted job claimed")
		}
		if dl, _ := q.DeadLetters(ctx); len(dl) != 1 || dl[0].ID != fourth.ID {
			t.Fatalf("expired lease not dead-lettered: %+v", dl)
		}
		other, ok, err := q.Claim(ctx, ports.ClaimOptions{Now: opts.Now, Lease: time.Minute})
		if err != nil || !ok || other.ID != "o1" {
			t.Fatalf("other: %+v %v", other, err)
		}
		if _, ok, _ := q.Dequeue(ctx); ok {
			t.Fatal("dequeue took a leased or dead job")
		}
		must(t, q.Ack(ctx, other))
		if q.Len() != 1 {
			t.Fatalf("len %d", q.Len())
		}
	})
}
