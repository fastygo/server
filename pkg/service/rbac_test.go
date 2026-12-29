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
)

const rbacSchema = `{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"rbac","collections":[
{"name":"people","fields":[{"name":"name","type":"string","required":true},{"name":"email","type":"email"},{"name":"note","type":"string"}]},
{"name":"vault","pii":true,"fields":[{"name":"v","type":"string"}]}]}`

type echoModule struct{ svc *service.CoreService }
type echoOut struct {
	One  *domain.Record
	Many []domain.Record
}

func (echoModule) Name() string { return "echo" }
func (m echoModule) Actions() map[string]ports.ActionHandler {
	return map[string]ports.ActionHandler{
		"touch": func(ctx context.Context, req ports.ActionRequest) (any, error) {
			rec, err := m.svc.GetRecord(ctx, req.Principal, req.DatasetID, "people", "p1")
			if err != nil {
				return nil, err
			}
			if rec.Data["email"] == nil {
				return nil, errors.New("module must see full record")
			}
			upd, err := m.svc.PatchRecord(ctx, req.Principal, req.DatasetID, "people", "p1", map[string]any{"email": "x@y.z"}, rec.Version)
			if err != nil {
				return nil, err
			}
			return map[string]any{"rec": upd, "out": echoOut{One: &upd, Many: []domain.Record{upd}}}, nil
		},
	}
}
func (echoModule) ActionCapabilities() map[string]domain.Capability {
	return map[string]domain.Capability{"touch": domain.CapRecordsWrite}
}
func (echoModule) MCPTools() []ports.MCPToolSpec { return nil }

func scoped(t *testing.T, grants ...domain.Grant) domain.ScopedPrincipal {
	t.Helper()
	p, err := domain.NewScopedPrincipal("u", grants...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDatasetScopedRBAC(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	if err := svc.RegisterModule(echoModule{svc}); err != nil {
		t.Fatal(err)
	}
	admin := domain.OfflinePrincipal{}
	for _, id := range []string{"a", "b"} {
		if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: id, Name: id, EntityModel: json.RawMessage(rbacSchema)}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.CreateRecord(ctx, admin, id, "people", "p1", map[string]any{"name": "Ann", "email": "a@b.c"}); err != nil {
			t.Fatal(err)
		}
	}
	forbidden := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("%s: want forbidden, got %v", name, err)
		}
	}

	none := scoped(t)
	_, err := svc.ListDatasets(ctx, none)
	forbidden("no grants", err)

	reader := scoped(t, domain.Grant{Dataset: "a", Role: domain.RoleRead})
	list, err := svc.ListDatasets(ctx, reader)
	if err != nil || len(list) != 1 || list[0].ID != "a" {
		t.Fatalf("list=%v err=%v", list, err)
	}
	if _, err := svc.GetRecord(ctx, reader, "a", "people", "p1"); err != nil {
		t.Fatal(err)
	}
	_, err = svc.ListRecords(ctx, reader, "b", "people")
	forbidden("other dataset", err)
	_, err = svc.CreateRecord(ctx, reader, "a", "people", "", map[string]any{"name": "x"})
	forbidden("reader write", err)

	writer := scoped(t, domain.Grant{Dataset: "a", Role: domain.RoleWrite}, domain.Grant{Dataset: "b", Role: domain.RoleAdmin, PII: true})
	rec, err := svc.PatchRecord(ctx, writer, "a", "people", "p1", map[string]any{"note": "n"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, leaked := rec.Data["email"]; leaked {
		t.Fatal("patch leaked PII")
	}
	_, err = svc.PatchRecord(ctx, writer, "a", "people", "p1", map[string]any{"email": "q@q.q"}, rec.Version)
	forbidden("pii write", err)
	_, err = svc.CreateRecord(ctx, writer, "a", "vault", "", map[string]any{"v": "1"})
	forbidden("pii collection", err)
	_, err = svc.DeleteRecord(ctx, writer, "a", "vault", "x")
	forbidden("pii delete", err)
	_, err = svc.DeleteRecord(ctx, writer, "a", "missing", "x")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown collection: %v", err)
	}
	_, err = svc.SetDatasetSchema(ctx, writer, "a", json.RawMessage(rbacSchema))
	forbidden("writer schema", err)
	_, err = svc.ExportSnapshot(ctx, writer, "a", 0)
	forbidden("writer snapshot", err)
	if _, err := svc.ExportSnapshot(ctx, writer, "b", 0); err != nil {
		t.Fatal(err)
	}

	out, err := svc.ExecuteAction(ctx, writer, "a", "echo.touch", nil)
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	o := m["out"].(echoOut)
	for _, r := range []domain.Record{m["rec"].(domain.Record), *o.One, o.Many[0]} {
		if _, leaked := r.Data["email"]; leaked || r.Data["name"] != "Ann" {
			t.Fatalf("bad redaction: %v", r.Data)
		}
	}
	_, err = svc.ExecuteAction(ctx, reader, "b", "echo.touch", nil)
	forbidden("action other dataset", err)

	dsAdmin := scoped(t, domain.Grant{Dataset: "a", Role: domain.RoleAdmin})
	_, err = svc.ExportSnapshot(ctx, dsAdmin, "a", 0)
	forbidden("snapshot pii", err)
	forbidden("apply pii", svc.ApplySnapshot(ctx, dsAdmin, domain.Snapshot{DatasetID: "a"}))

	if err := svc.RegisterMutationBinding(ctx, dsAdmin, "a", domain.MutationBinding{Name: "bad", Collection: "people", AllowedFields: []string{"zzz"}}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("want validation, got %v", err)
	}
	if err := svc.RegisterMutationBinding(ctx, dsAdmin, "a", domain.MutationBinding{Name: "form", Collection: "people", AllowedFields: []string{"name", "email"}}); err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.SubmitIntake(ctx, writer, "a", "form", domain.IntakeEnvelope{SourceDatasetID: "s", Payload: map[string]any{"name": "n", "note": "x"}})
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("want validation, got %v", err)
	}
	in, _, err := svc.SubmitIntake(ctx, writer, "a", "form", domain.IntakeEnvelope{SourceDatasetID: "s", Payload: map[string]any{"name": "n", "email": "e@e.e"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, leaked := in.Data["email"]; leaked {
		t.Fatal("intake leaked PII")
	}
}

func TestScopedPrincipalValidation(t *testing.T) {
	if _, err := domain.NewScopedPrincipal(""); err == nil {
		t.Fatal("empty id")
	}
	if _, err := domain.NewScopedPrincipal("u", domain.Grant{Dataset: "BAD", Role: domain.RoleRead}); err == nil {
		t.Fatal("bad dataset")
	}
	if domain.CanOn(nil, "a", domain.CapRecordsRead) {
		t.Fatal("nil principal")
	}
	p := scoped(t, domain.Grant{Dataset: domain.AllDatasets, Role: domain.RoleAdmin, PII: true}).Restrict(domain.DefaultAgentPrincipal("u"))
	if p.ID() != "u" || p.HasOn("x", domain.CapPIIRead) || !p.HasOn("x", domain.CapRecordsWrite) {
		t.Fatal("restrict failed")
	}
}
