package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

type flowModule struct{ svc *service.CoreService }

func (flowModule) Name() string { return "flow" }
func (m flowModule) Actions() map[string]ports.ActionHandler {
	return map[string]ports.ActionHandler{"go": func(ctx context.Context, req ports.ActionRequest) (any, error) {
		rec, err := m.svc.GetRecord(ctx, req.Principal, req.DatasetID, "people", "p")
		if err != nil {
			return nil, err
		}
		if _, err := m.svc.CreateRecord(ctx, req.Principal, req.DatasetID, "vault", "", map[string]any{"v": "log"}); err != nil {
			return nil, err
		}
		return m.svc.PatchRecord(ctx, req.Principal, req.DatasetID, "people", "p", map[string]any{"note": "done"}, rec.Version)
	}}
}
func (flowModule) ActionCapabilities() map[string]domain.Capability {
	return map[string]domain.Capability{"go": domain.CapRecordsWrite}
}
func (flowModule) MCPTools() []ports.MCPToolSpec { return nil }
func (flowModule) Bind(m entity.Model) (ports.ModuleBinding, error) {
	err := m.Require("flow").Collection("people").Collection("vault").Collection("").
		Field("people", "note", "string").Field("people", "").Field("nope", "x").
		Values("people", "note", "x").Values("nope", "x").Writable("vault", "v").Writable("nope").
		Check(true, "never").Err()
	return ports.ModuleBinding{
		Guards: []ports.WriteGuard{
			{Collection: "vault", Managed: true},
			{Collection: "people", Fields: map[string]ports.FieldGuard{
				"note": {Initial: []string{"new"}},
				"name": {LockedWhen: map[string]string{"note": "done"}},
			}},
		},
		Indexes: []domain.IndexSpec{{Name: "flow_name", Collection: "people", Fields: []string{"name"}}},
	}, err
}

func TestMountModuleGuardsAndCompatibility(t *testing.T) {
	ctx := context.Background()
	svc := rbacService(t)
	admin := domain.OfflinePrincipal{}
	_ = svc.RegisterModule(flowModule{svc})
	_ = svc.RegisterModule(stubModule{})
	if err := svc.MountModule(ctx, domain.DefaultAgentPrincipal("x"), "a", "flow"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"a", "none"}, {"a", "demo"}, {"zz", "flow"}} {
		if err := svc.MountModule(ctx, admin, c[0], c[1]); err == nil {
			t.Fatalf("mounted %v", c)
		}
	}
	other := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"o","collections":[{"name":"people","fields":[{"name":"note","type":"integer"}]}]}`)
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "b", Name: "b", EntityModel: other}); err != nil {
		t.Fatal(err)
	}
	err := svc.MountModule(ctx, admin, "b", "flow")
	if err == nil || !strings.Contains(err.Error(), "missing collection \"vault\"") || !strings.Contains(err.Error(), "want string") {
		t.Fatalf("compat: %v", err)
	}
	if _, err := svc.ExecuteAction(ctx, admin, "b", "flow.go", nil); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("action on incompatible schema: %v", err)
	}
	if _, err := svc.ExecuteAction(ctx, admin, "zz", "flow.go", nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("action on missing dataset: %v", err)
	}
	if err := svc.MountModule(ctx, admin, "a", "flow"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, admin, "a", "people", "x", map[string]any{"name": "n", "note": "done"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("guarded create: %v", err)
	}
	rec, err := svc.CreateRecord(ctx, admin, "a", "people", "p", map[string]any{"name": "n"})
	if err != nil || rec.Data["note"] != "new" {
		t.Fatalf("default: %+v %v", rec, err)
	}
	if _, err := svc.PatchRecord(ctx, admin, "a", "people", "p", map[string]any{"note": "done"}, 1); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("guarded patch: %v", err)
	}
	rec, err = svc.PatchRecord(ctx, admin, "a", "people", "p", map[string]any{"name": "m", "note": "new"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, admin, "a", "vault", "", map[string]any{"v": "x"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("managed create: %v", err)
	}
	if _, err := svc.ExecuteAction(ctx, admin, "a", "flow.go", nil); err != nil {
		t.Fatal(err)
	}
	rec, _ = svc.GetRecord(ctx, admin, "a", "people", "p")
	if _, err := svc.PatchRecord(ctx, admin, "a", "people", "p", map[string]any{"name": "z"}, rec.Version); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("locked patch: %v", err)
	}
	logs, _ := svc.ListRecords(ctx, admin, "a", "vault")
	if _, err := svc.PatchRecord(ctx, admin, "a", "vault", logs[0].ID, map[string]any{"v": "y"}, 1); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("managed patch: %v", err)
	}
	if _, err := svc.DeleteRecord(ctx, admin, "a", "vault", logs[0].ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("managed delete: %v", err)
	}
	_ = svc.RegisterMutationBinding(ctx, admin, "a", domain.MutationBinding{Name: "f", Collection: "vault"})
	if _, _, err := svc.SubmitIntake(ctx, admin, "a", "f", domain.IntakeEnvelope{SourceDatasetID: "s", Payload: map[string]any{"v": "x"}}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("managed intake: %v", err)
	}
	if _, err := svc.SetDatasetSchema(ctx, admin, "a", other); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("schema change: %v", err)
	}
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "a", Name: "a", EntityModel: other}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("dataset overwrite: %v", err)
	}
	if _, err := svc.SetDatasetSchema(ctx, admin, "a", json.RawMessage(rbacSchema)); err != nil {
		t.Fatal(err)
	}
}

func TestRequirements(t *testing.T) {
	m := entity.Model{Name: "m", Collections: []entity.Collection{{Name: "c", Fields: []entity.Field{{Name: "s", Type: "enum", Required: true, Values: []string{"a"}}}}}}
	err := m.Require("x").Collection("c").Field("c", "zz").Values("c", "s", "a", "b").Writable("c").Check(false, "custom").Check(false, "custom").Err()
	for _, want := range []string{"missing field", "lacks value", "never written", "custom"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q in %v", want, err)
		}
	}
}
