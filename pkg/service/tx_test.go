package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/sqlite"
)

type unwrappingStore struct{ ports.Store }

func (u unwrappingStore) Unwrap() ports.Store { return u.Store }

func TestAtomicRequiresTransactor(t *testing.T) {
	ctx := context.Background()
	base := memory.NewStore()
	hidden := struct{ ports.Store }{base}
	ran := false
	err := service.NewCoreService(hidden, hidden, hidden, hidden, hidden).Atomic(ctx, func(context.Context) error { ran = true; return nil })
	if !errors.Is(err, domain.ErrTransactionRequired) || ran {
		t.Fatalf("expected ErrTransactionRequired, got %v", err)
	}
	for _, st := range []ports.Store{base, unwrappingStore{base}} {
		svc := service.NewCoreService(st, st, st, st, st)
		if err := svc.Atomic(ctx, func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	// Any transactional port is enough.
	if err := service.NewCoreService(hidden, hidden, hidden, hidden, base).Atomic(ctx, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestIntakeRetryWithFullyWrappedStore(t *testing.T) {
	ctx := context.Background()
	p := domain.OfflinePrincipal{}
	base, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	flaky := &failOnceRecordStore{Store: base, failCreate: true}
	svc := service.NewCoreService(flaky, flaky, flaky, flaky, flaky)
	if _, err := svc.CreateDataset(ctx, p, domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(auditSchema)}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterMutationBinding(ctx, p, "app", domain.MutationBinding{Name: "contact", Collection: "leads"}); err != nil {
		t.Fatal(err)
	}
	env := domain.IntakeEnvelope{SourceDatasetID: "site", IdempotencyKey: "idem-1", Payload: map[string]any{"title": "Alice"}}
	if _, _, err := svc.SubmitIntake(ctx, p, "app", "contact", env); err == nil {
		t.Fatal("expected failure")
	}
	rec, dup, err := svc.SubmitIntake(ctx, p, "app", "contact", env)
	if err != nil || dup || rec.Data["title"] != "Alice" {
		t.Fatalf("retry: %+v %v %v", rec, dup, err)
	}
	again, dup, err := svc.SubmitIntake(ctx, p, "app", "contact", env)
	if err != nil || !dup || again.ID != rec.ID {
		t.Fatalf("duplicate: %+v %v %v", again, dup, err)
	}
}
