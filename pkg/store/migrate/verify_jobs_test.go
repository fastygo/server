package migrate_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/migrate"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestVerifyComparesJobContents(t *testing.T) {
	ctx := context.Background()
	opts := migrate.Options{IncludeJobs: true}
	job := domain.Job{ID: "j1", DatasetID: "a", Topic: "t", Payload: json.RawMessage(`{"b":1, "a":2}`), IdempotencyKey: "k"}
	src := memory.NewStore()
	_ = src.Enqueue(ctx, job)
	_ = src.Enqueue(ctx, domain.Job{ID: "j2", DatasetID: "a", Topic: "t"})

	dst, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if _, err := migrate.CopyAllWithOptions(ctx, src, dst, opts); err != nil {
		t.Fatal(err)
	}
	if rep, err := migrate.Verify(ctx, src, dst, opts); err != nil || rep.Jobs != 2 {
		t.Fatalf("copied queue rejected: %+v %v", rep, err)
	}

	for name, mutate := range map[string]func(*domain.Job){
		"id":      func(j *domain.Job) { j.ID = "other" },
		"topic":   func(j *domain.Job) { j.Topic = "other" },
		"payload": func(j *domain.Job) { j.Payload = json.RawMessage(`{"a":3}`) },
		"dead":    func(j *domain.Job) { j.Dead = true },
	} {
		other := memory.NewStore()
		j := job
		mutate(&j)
		_ = other.Enqueue(ctx, j)
		_ = other.Enqueue(ctx, domain.Job{ID: "j2", DatasetID: "a", Topic: "t"})
		if _, err := migrate.Verify(ctx, src, other, opts); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("%s mismatch not detected: %v", name, err)
		}
	}
	if _, err := migrate.Verify(ctx, src, struct{ ports.Store }{dst}, opts); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected failure without job listing: %v", err)
	}
}
