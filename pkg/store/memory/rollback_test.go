package memory_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestRollbackRestoresAuxiliaryData(t *testing.T) {
	ctx := context.Background()
	s := memory.NewStore()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SaveDataset(ctx, domain.Dataset{ID: "aux", Name: "Aux"}))
	_, err := s.CreateRecord(ctx, domain.Record{ID: "r", DatasetID: "aux", Collection: "items", Data: map[string]any{"v": "1"}})
	must(err)
	_, err = s.DeleteRecord(ctx, "aux", "items", "r")
	must(err)
	must(s.ImportIdempotency(ctx, "aux", map[string]string{"key": "r"}))
	digest, err := s.PutBlob(ctx, []byte("original"))
	must(err)
	must(s.Enqueue(ctx, domain.Job{ID: "j1", DatasetID: "aux", Topic: "event", Payload: json.RawMessage(`{}`)}))

	failure := errors.New("rollback")
	err = s.WithinTx(ctx, func(tx context.Context) error {
		if err := s.DeleteDataset(tx, "aux"); err != nil {
			return err
		}
		if _, err := s.PutBlob(tx, []byte("new")); err != nil {
			return err
		}
		if _, _, err := s.Dequeue(tx); err != nil {
			return err
		}
		return s.WithinTx(tx, func(context.Context) error { return failure })
	})
	if !errors.Is(err, failure) {
		t.Fatalf("got %v", err)
	}
	if _, err := s.GetDataset(ctx, "aux"); err != nil {
		t.Fatal(err)
	}
	ids, err := s.ExportIdempotency(ctx, "aux")
	must(err)
	if ids["key"] != "r" {
		t.Fatalf("idempotency lost: %v", ids)
	}
	blobs, err := s.ListBlobs(ctx)
	must(err)
	if len(blobs) != 1 || blobs[0] != digest {
		t.Fatalf("unexpected blobs: %v", blobs)
	}
	jobs, err := s.ListJobs(ctx)
	must(err)
	if len(jobs) != 1 {
		t.Fatalf("unexpected jobs: %v", jobs)
	}
	_, err = s.CreateRecord(ctx, domain.Record{ID: "other", DatasetID: "aux", Collection: "items", Data: map[string]any{}})
	must(err)
	_, err = s.DeleteRecord(ctx, "aux", "items", "other")
	must(err)
	_, err = s.CreateRecord(ctx, domain.Record{ID: "r", DatasetID: "aux", Collection: "items", Data: map[string]any{}})
	must(err)
	snap, err := s.ExportSnapshot(ctx, "aux", 0)
	must(err)
	if len(snap.Tombstones) != 1 || snap.Tombstones[0].ID != "other" {
		t.Fatalf("unexpected tombstones: %+v", snap.Tombstones)
	}
}

func TestRollbackIsolatesConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	s := memory.NewStore()
	done := make(chan error, 1)
	err := s.WithinTx(ctx, func(tx context.Context) error {
		go func() {
			done <- s.SaveDataset(ctx, domain.Dataset{ID: "concurrent", Name: "Concurrent"})
		}()
		return errors.New("rollback")
	})
	if err == nil {
		t.Fatal("expected rollback")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetDataset(ctx, "concurrent"); err != nil {
		t.Fatalf("concurrent write lost: %v", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.WithinTx(canceled, func(context.Context) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
