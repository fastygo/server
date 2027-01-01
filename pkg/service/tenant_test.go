package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/sqlite"
)

const tenantModel = `{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"crm","collections":[{"name":"deals","fields":[
	{"name":"title","type":"string","required":true},
	{"name":"team_id","type":"string"},
	{"name":"stage","type":"string"}]}]}`

func setupTenant(t *testing.T) (*service.CoreService, domain.Principal, domain.Principal, domain.Principal) {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "crm", Name: "CRM", EntityModel: json.RawMessage(tenantModel)}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetTenantField("team_id"); err != nil {
		t.Fatal(err)
	}
	for i, team := range []string{"a", "a", "b"} {
		if _, err := svc.CreateRecord(ctx, admin, "crm", "deals", fmt.Sprintf("d%d", i), map[string]any{"title": "t", "team_id": team, "stage": "new"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.RegisterMutationBinding(ctx, admin, "crm", domain.MutationBinding{Name: "lead", Collection: "deals"}); err != nil {
		t.Fatal(err)
	}
	pa := domain.WithTenant(domain.NewTokenPrincipal("a", domain.CapRecordsRead, domain.CapRecordsWrite, domain.CapMutationIntake, domain.CapActionsExecute), "a")
	pb := domain.WithTenant(domain.NewTokenPrincipal("b", domain.CapRecordsRead, domain.CapRecordsWrite, domain.CapMutationIntake, domain.CapActionsExecute), "b")
	return svc, admin, pa, pb
}

func TestTenantIsolationInService(t *testing.T) {
	ctx := context.Background()
	svc, admin, pa, pb := setupTenant(t)

	rows, err := svc.ListRecords(ctx, pa, "crm", "deals")
	if err != nil || len(rows) != 2 {
		t.Fatalf("tenant a list: %d %v", len(rows), err)
	}
	if rows, err = svc.ListRecords(ctx, admin, "crm", "deals"); err != nil || len(rows) != 3 {
		t.Fatalf("admin list: %d %v", len(rows), err)
	}
	_, errOther := svc.GetRecord(ctx, pb, "crm", "deals", "d0")
	_, errMissing := svc.GetRecord(ctx, pb, "crm", "deals", "missing")
	if !errors.Is(errOther, domain.ErrNotFound) || errOther.Error() == "" || !errors.Is(errMissing, domain.ErrNotFound) {
		t.Fatalf("other %v missing %v", errOther, errMissing)
	}
	if _, err := svc.PatchRecord(ctx, pb, "crm", "deals", "d0", map[string]any{"stage": "won"}, 1); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("patch other tenant: %v", err)
	}
	if _, err := svc.PatchRecord(ctx, pa, "crm", "deals", "d0", map[string]any{"team_id": "b"}, 1); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("tenant column change: %v", err)
	}
	if _, err := svc.PatchRecord(ctx, pa, "crm", "deals", "d0", map[string]any{"team_id": "a"}, 1); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("tenant column in patch: %v", err)
	}
	if _, err := svc.DeleteRecord(ctx, pb, "crm", "deals", "d0"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete other tenant: %v", err)
	}

	rec, err := svc.CreateRecord(ctx, pa, "crm", "deals", "d9", map[string]any{"title": "new"})
	if err != nil || rec.Data["team_id"] != "a" {
		t.Fatalf("create stamps tenant: %+v %v", rec.Data, err)
	}
	if _, err := svc.CreateRecord(ctx, pa, "crm", "deals", "d8", map[string]any{"title": "new", "team_id": "b"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("create for other tenant: %v", err)
	}

	in, _, err := svc.SubmitIntake(ctx, pb, "crm", "lead", domain.IntakeEnvelope{SourceDatasetID: "site", Payload: map[string]any{"title": "lead"}})
	if err != nil || in.Data["team_id"] != "b" {
		t.Fatalf("intake stamps tenant: %+v %v", in.Data, err)
	}

	page, err := svc.ListRecordsQuery(ctx, pa, "crm", "deals", domain.ListQuery{Filters: []domain.Eq{{Field: "stage", Value: "new"}}, Limit: 1})
	if err != nil || len(page.Records) != 1 || page.NextCursor == "" {
		t.Fatalf("list query: %+v %v", page, err)
	}
	page2, err := svc.ListRecordsQuery(ctx, pa, "crm", "deals", domain.ListQuery{Filters: []domain.Eq{{Field: "stage", Value: "new"}}, Limit: 5, Cursor: page.NextCursor})
	if err != nil || len(page2.Records) != 1 {
		t.Fatalf("list query page 2: %d %v", len(page2.Records), err)
	}
}

func TestTenantScopeReachesModuleActions(t *testing.T) {
	ctx := context.Background()
	svc, _, _, pb := setupTenant(t)
	if err := svc.RegisterModule(actionModule{svc: svc}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExecuteAction(ctx, pb, "crm", "crm.touch", json.RawMessage(`{"id":"d0"}`)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("action read other tenant through service: %v", err)
	}
	// direct uses an unscoped principal, but the action context carries tenant b.
	if _, err := svc.ExecuteAction(ctx, pb, "crm", "crm.direct", json.RawMessage(`{"id":"d0"}`)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("action context read other tenant: %v", err)
	}
	if _, err := svc.ExecuteAction(ctx, pb, "crm", "crm.direct", json.RawMessage(`{"id":"d2"}`)); err != nil {
		t.Fatalf("action context read own tenant: %v", err)
	}
}

type actionModule struct{ svc *service.CoreService }

func (actionModule) Name() string { return "crm" }
func (m actionModule) Actions() map[string]ports.ActionHandler {
	get := func(p func(req ports.ActionRequest) domain.Principal) ports.ActionHandler {
		return func(ctx context.Context, req ports.ActionRequest) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(req.Input, &in)
			return m.svc.GetRecord(ctx, p(req), req.DatasetID, "deals", in.ID)
		}
	}
	return map[string]ports.ActionHandler{
		"touch":  get(func(req ports.ActionRequest) domain.Principal { return req.Principal }),
		"direct": get(func(ports.ActionRequest) domain.Principal { return domain.OfflinePrincipal{} }),
	}
}
func (actionModule) ActionCapabilities() map[string]domain.Capability { return nil }
func (actionModule) MCPTools() []ports.MCPToolSpec                    { return nil }
