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

const auditSchema = `{
  "$schema": "urn:smarty-cab:entity:3",
  "name": "audit", "version": 3,
  "collections": [
    {
      "name": "leads",
      "fields": [
        {"name": "title", "type": "string", "required": true},
        {"name": "score", "type": "integer"},
        {"name": "active", "type": "boolean"}
      ]
    }
  ]
}`

const auditSchemaV2 = `{
  "$schema": "urn:smarty-cab:entity:3",
  "name": "audit", "version": 3,
  "collections": [
    {
      "name": "leads",
      "fields": [
        {"name": "title", "type": "string", "required": true},
        {"name": "score", "type": "integer"},
        {"name": "active", "type": "boolean"},
        {"name": "source", "type": "string", "required": true}
      ]
    }
  ]
}`

func TestAuditStaleSnapshotRejectedInSQLiteAndMemory(t *testing.T) {
	ctx := context.Background()
	p := domain.OfflinePrincipal{}

	for _, tc := range []struct {
		name  string
		build func(t *testing.T) ports.Store
	}{
		{"memory", func(t *testing.T) ports.Store { return memory.NewStore() }},
		{"sqlite", func(t *testing.T) ports.Store {
			st, err := sqlite.Open(ctx, ":memory:")
			if err != nil {
				t.Fatalf("sqlite.Open: %v", err)
			}
			t.Cleanup(func() { _ = st.Close() })
			return st
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := tc.build(t)
			svc := service.NewCoreService(st, st, st, st, st)
			if _, err := svc.CreateDataset(ctx, p, domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(auditSchema)}); err != nil {
				t.Fatalf("CreateDataset: %v", err)
			}
			rec, err := svc.CreateRecord(ctx, p, "app", "leads", "r1", map[string]any{"title": "v1"})
			if err != nil {
				t.Fatalf("CreateRecord: %v", err)
			}
			snapV1, err := svc.ExportSnapshot(ctx, p, "app", 0)
			if err != nil {
				t.Fatalf("ExportSnapshot: %v", err)
			}
			if _, err := svc.PatchRecord(ctx, p, "app", "leads", rec.ID, map[string]any{"title": "v2"}, rec.Version); err != nil {
				t.Fatalf("PatchRecord: %v", err)
			}
			if err := svc.ApplySnapshot(ctx, p, snapV1); !errors.Is(err, domain.ErrVersionConflict) {
				t.Fatalf("expected ErrVersionConflict applying stale snapshot, got: %v", err)
			}
			got, err := svc.GetRecord(ctx, p, "app", "leads", "r1")
			if err != nil {
				t.Fatalf("GetRecord: %v", err)
			}
			if got.Version != 2 || got.Data["title"] != "v2" {
				t.Fatalf("record was overwritten by stale snapshot: v=%d title=%v", got.Version, got.Data["title"])
			}
		})
	}
}

func TestAuditDeleteAndRecreateSameIDSurvivesSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	p := domain.OfflinePrincipal{}

	src, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("src sqlite.Open: %v", err)
	}
	defer src.Close()
	dst, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("dst sqlite.Open: %v", err)
	}
	defer dst.Close()

	srcSvc := service.NewCoreService(src, src, src, src, src)
	dstSvc := service.NewCoreService(dst, dst, dst, dst, dst)
	ds := domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(auditSchema)}
	if _, err := srcSvc.CreateDataset(ctx, p, ds); err != nil {
		t.Fatalf("src CreateDataset: %v", err)
	}
	if _, err := dstSvc.CreateDataset(ctx, p, ds); err != nil {
		t.Fatalf("dst CreateDataset: %v", err)
	}

	if _, err := srcSvc.CreateRecord(ctx, p, "app", "leads", "same-id", map[string]any{"title": "first"}); err != nil {
		t.Fatalf("create 1: %v", err)
	}
	if _, err := srcSvc.DeleteRecord(ctx, p, "app", "leads", "same-id"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := srcSvc.CreateRecord(ctx, p, "app", "leads", "same-id", map[string]any{"title": "recreated"}); err != nil {
		t.Fatalf("recreate: %v", err)
	}

	snap, err := srcSvc.ExportSnapshot(ctx, p, "app", 0)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if err := dstSvc.ApplySnapshot(ctx, p, snap); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	got, err := dstSvc.GetRecord(ctx, p, "app", "leads", "same-id")
	if err != nil {
		t.Fatalf("recreated record disappeared after restore: %v", err)
	}
	if got.Data["title"] != "recreated" {
		t.Fatalf("unexpected recreated payload: %v", got.Data)
	}
}

type failOnceRecordStore struct {
	ports.Store
	failCreate bool
}

func (f *failOnceRecordStore) CreateRecord(ctx context.Context, rec domain.Record) (domain.Record, error) {
	if f.failCreate {
		f.failCreate = false
		return domain.Record{}, errors.New("simulated storage write failure")
	}
	return f.Store.CreateRecord(ctx, rec)
}

func TestAuditSubmitIntakeRollsBackIdempotencyOnCreateFailure(t *testing.T) {
	ctx := context.Background()
	p := domain.OfflinePrincipal{}

	base, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer base.Close()
	flaky := &failOnceRecordStore{Store: base, failCreate: true}

	svc := service.NewCoreService(base, flaky, base, base, base)
	if _, err := svc.CreateDataset(ctx, p, domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(auditSchema)}); err != nil {
		t.Fatalf("CreateDataset: %v", err)
	}
	if err := svc.RegisterMutationBinding(ctx, p, "app", domain.MutationBinding{Name: "contact", Collection: "leads"}); err != nil {
		t.Fatalf("RegisterMutationBinding: %v", err)
	}

	env := domain.IntakeEnvelope{
		SourceDatasetID: "site",
		IdempotencyKey:  "idem-1",
		Payload:         map[string]any{"title": "Alice"},
	}
	if _, _, err := svc.SubmitIntake(ctx, p, "app", "contact", env); err == nil {
		t.Fatalf("expected simulated failure on first attempt")
	}

	rec, dup, err := svc.SubmitIntake(ctx, p, "app", "contact", env)
	if err != nil {
		t.Fatalf("retry after failed create should succeed, got: %v", err)
	}
	if dup {
		t.Fatalf("expected duplicate=false after rolled-back failed create")
	}
	if rec.Data["title"] != "Alice" {
		t.Fatalf("unexpected record payload: %v", rec.Data)
	}
}

func TestAuditEntityValidateRecordEnforcesFieldTypes(t *testing.T) {
	ctx := context.Background()
	p := domain.OfflinePrincipal{}
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)

	if _, err := svc.CreateDataset(ctx, p, domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(auditSchema)}); err != nil {
		t.Fatalf("CreateDataset: %v", err)
	}
	if _, err := svc.CreateRecord(ctx, p, "app", "leads", "bad-str", map[string]any{"title": 12345}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation when number passed for string field, got: %v", err)
	}
	if _, err := svc.CreateRecord(ctx, p, "app", "leads", "bad-int", map[string]any{"title": "ok", "score": "high"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation when string passed for integer field, got: %v", err)
	}
	if _, err := svc.CreateRecord(ctx, p, "app", "leads", "bad-bool", map[string]any{"title": "ok", "active": "yes"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation when string passed for boolean field, got: %v", err)
	}
	if _, err := svc.CreateRecord(ctx, p, "app", "leads", "good", map[string]any{"title": "ok", "score": 42, "active": true}); err != nil {
		t.Fatalf("expected valid typed record to pass, got: %v", err)
	}
}

func TestAuditMultiInstanceBindingsAndLiveSchemaReload(t *testing.T) {
	ctx := context.Background()
	p := domain.OfflinePrincipal{}
	st, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer st.Close()

	replica1 := service.NewCoreService(st, st, st, st, st)
	replica2 := service.NewCoreService(st, st, st, st, st)

	if _, err := replica1.CreateDataset(ctx, p, domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(auditSchema)}); err != nil {
		t.Fatalf("CreateDataset: %v", err)
	}
	if err := replica1.RegisterMutationBinding(ctx, p, "app", domain.MutationBinding{Name: "web_form", Collection: "leads"}); err != nil {
		t.Fatalf("RegisterMutationBinding on replica1: %v", err)
	}

	// Replica 2 must see the persisted MutationBinding registered by replica 1.
	if _, _, err := replica2.SubmitIntake(ctx, p, "app", "web_form", domain.IntakeEnvelope{
		SourceDatasetID: "site",
		Payload:         map[string]any{"title": "From Replica 2"},
	}); err != nil {
		t.Fatalf("replica2 SubmitIntake failed to see binding: %v", err)
	}

	// Replica 1 updates schema to require `source`; replica 2 must enforce it immediately.
	if _, err := replica1.SetDatasetSchema(ctx, p, "app", json.RawMessage(auditSchemaV2)); err != nil {
		t.Fatalf("replica1 SetDatasetSchema: %v", err)
	}
	if _, err := replica2.CreateRecord(ctx, p, "app", "leads", "r-missing-source", map[string]any{"title": "Stale?"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("replica2 used stale cached schema instead of requiring source, got: %v", err)
	}
}

func TestAuditWithinTxRollsBackRecordsAndOutboxJobs(t *testing.T) {
	ctx := context.Background()
	p := domain.OfflinePrincipal{}

	for _, tc := range []struct {
		name  string
		build func(t *testing.T) ports.Store
	}{
		{"memory", func(t *testing.T) ports.Store { return memory.NewStore() }},
		{"sqlite", func(t *testing.T) ports.Store {
			st, err := sqlite.Open(ctx, ":memory:")
			if err != nil {
				t.Fatalf("sqlite.Open: %v", err)
			}
			t.Cleanup(func() { _ = st.Close() })
			return st
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := tc.build(t)
			svc := service.NewCoreService(st, st, st, st, st)
			if _, err := svc.CreateDataset(ctx, p, domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(auditSchema)}); err != nil {
				t.Fatalf("CreateDataset: %v", err)
			}
			err := svc.WithinTx(ctx, func(txCtx context.Context) error {
				if _, err := svc.CreateRecord(txCtx, p, "app", "leads", "tx-1", map[string]any{"title": "Rolled Back"}); err != nil {
					return err
				}
				if err := svc.Jobs().Enqueue(txCtx, domain.Job{ID: "j1", DatasetID: "app", Topic: "lead.created", Payload: json.RawMessage(`{}`)}); err != nil {
					return err
				}
				return errors.New("abort tx")
			})
			if err == nil {
				t.Fatalf("expected WithinTx error")
			}
			if _, err := svc.GetRecord(ctx, p, "app", "leads", "tx-1"); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("expected rolled-back record to not exist, got: %v", err)
			}
			if svc.Jobs().Len() != 0 {
				t.Fatalf("expected rolled-back outbox job queue to be empty, got len=%d", svc.Jobs().Len())
			}
		})
	}
}
