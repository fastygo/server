package tenanttest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

// RunPIMKeys checks uniqueWith enforcement, attribute validation and tenant-scoped duplicate IDs.
func RunPIMKeys(t *testing.T, open func(*testing.T) ports.Store) {
	ctx := context.Background()
	st := open(t)
	t.Cleanup(func() { st.Close() })
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	raw, err := os.ReadFile("../../entity/testdata/upstream/examples/pim/catalog.entity.json")
	if err != nil {
		t.Fatal(err)
	}
	ds, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "pim", Name: "pim", EntityModel: raw})
	if err != nil {
		t.Fatal(err)
	}
	model, err := svc.DatasetModel(ctx, admin, ds.ID)
	if err != nil {
		t.Fatal(err)
	}
	col, ok := model.CollectionByName("products")
	if !ok {
		t.Fatal("missing products")
	}
	specs := col.UniqueWithIndexes()
	if len(specs) != 1 || specs[0].Name != "entity_idx_a670f98cce2b82f47aede1d5" {
		t.Fatalf("index: %+v", specs)
	}
	is := st.(ports.IndexStore)
	got, err := is.GetIndex(ctx, "pim", "products", specs[0].Name)
	if err != nil || !got.Unique || len(got.Fields) != 2 || got.Fields[1] != "tenantId" {
		t.Fatalf("stored index: %+v %v", got, err)
	}

	product := func(id, tenant, sku string) error {
		_, err := svc.CreateRecord(ctx, admin, "pim", "products", id, map[string]any{
			"tenantId": tenant, "sku": sku, "title": "Shirt", "family": "apparel",
			"attributes": map[string]any{"color": "red", "size": "m"},
		})
		return err
	}
	if err := product("p1", "01ARZ3NDEKTSV4RRFFQ69G5FAV", "A-1"); err != nil {
		t.Fatal(err)
	}
	if err := product("p2", "01ARZ3NDEKTSV4RRFFQ69G5FAV", "A-1"); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("same tenant sku: %v", err)
	}
	if err := product("p3", "01ARZ3NDEKTSV4RRFFQ69G5FAW", "A-1"); err != nil {
		t.Fatalf("same sku in another tenant: %v", err)
	}
	if err := product("p4", "01ARZ3NDEKTSV4RRFFQ69G5FAV", "A-2"); err != nil {
		t.Fatal(err)
	}
	_, err = svc.CreateRecord(ctx, admin, "pim", "products", "p5", map[string]any{
		"tenantId": "01ARZ3NDEKTSV4RRFFQ69G5FAV", "sku": "A-3", "title": "Shirt", "family": "grocery",
		"attributes": map[string]any{"weightKg": "1.250"},
	})
	if err != nil {
		t.Fatal(err)
	}
	gotRec, err := svc.GetRecord(ctx, admin, "pim", "products", "p5")
	if err != nil {
		t.Fatal(err)
	}
	attrs, _ := gotRec.Data["attributes"].(map[string]any)
	if attrs["organic"] != false {
		t.Fatalf("default not applied: %+v", gotRec.Data)
	}
	_, err = svc.CreateRecord(ctx, admin, "pim", "products", "p6", map[string]any{
		"tenantId": "01ARZ3NDEKTSV4RRFFQ69G5FAV", "sku": "A-4", "title": "Shirt", "family": "apparel",
		"attributes": map[string]any{"color": "green", "size": "m"},
	})
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("bad attribute: %v", err)
	}

	h := testutil.Must(mcp.NewHandler(svc, func(*http.Request) domain.Principal { return admin }))
	body := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"records.create\",\"arguments\":{\"datasetId\":\"pim\",\"collection\":\"products\",\"id\":\"p7\",\"data\":{\"tenantId\":\"01ARZ3NDEKTSV4RRFFQ69G5FAV\",\"sku\":\"A-5\",\"title\":\"Shirt\",\"family\":\"apparel\",\"attributes\":{\"color\":\"red\"}}}}}"
	out := rpc(t, h, body)
	if !strings.Contains(out, "missing attribute") {
		t.Fatalf("mcp attribute error: %s", out)
	}

	modelJSON := json.RawMessage("{\"$schema\":\"urn:smarty-cab:entity:3\",\"version\":3,\"name\":\"crm\",\"collections\":[{\"name\":\"deals\",\"fields\":[{\"name\":\"title\",\"type\":\"string\"},{\"name\":\"tenant_id\",\"type\":\"string\"}]}]}")
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "ten", Name: "ten", EntityModel: modelJSON}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetTenantField("tenant_id"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, admin, "ten", "deals", "same", map[string]any{"title": "a", "tenant_id": "a"}); err != nil {
		t.Fatal(err)
	}
	nullAndPatch(t, open)
	emptyUniqueWith(t, open)
	attributeDefaults(t, open)

	pb := domain.WithTenant(domain.NewTokenPrincipal("b", domain.CapRecordsWrite, domain.CapRecordsRead), "b")
	_, err = svc.CreateRecord(ctx, pb, "ten", "deals", "same", map[string]any{"title": "b"})
	if err != nil {
		t.Fatalf("foreign tenant duplicate id: %v", err)
	}
	if rec, err := svc.GetRecord(ctx, pb, "ten", "deals", "same"); err != nil || rec.Data["title"] != "b" {
		t.Fatalf("tenant b reads its own record: %+v %v", rec.Data, err)
	}
	if rec, err := svc.GetRecord(ctx, admin, "ten", "deals", "same"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("unscoped read of an id shared by tenants: %+v %v", rec.Data, err)
	}
	pa := domain.WithTenant(domain.NewTokenPrincipal("a", domain.CapRecordsWrite), "a")
	_, err = svc.CreateRecord(ctx, pa, "ten", "deals", "same", map[string]any{"title": "a"})
	if !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("same tenant duplicate id: %v", err)
	}
}
