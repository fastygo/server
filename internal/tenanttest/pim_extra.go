package tenanttest

import (
	"context"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

func nullAndPatch(t *testing.T, open func(*testing.T) ports.Store) {
	ctx := context.Background()
	st := open(t)
	t.Cleanup(func() { st.Close() })
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	raw := []byte(`{
	  "$schema":"urn:smarty-cab:entity:3","version":3,"name":"catalog",
	  "collections":[{"name":"products","fields":[
	    {"name":"sku","type":"string","required":true,"uniqueWith":["tenant_id"]},
	    {"name":"tenant_id","type":"string"},
	    {"name":"family","type":"string","required":true},
	    {"name":"attributes","type":"json"}
	  ],
	  "attributeSets":[{"name":"apparel","attributes":[
	    {"name":"color","type":"enum","required":true,"options":[{"value":"red"},{"value":"blue"}]},
	    {"name":"size","type":"string","required":true}
	  ]}],
	  "attributeSetField":"family","attributesField":"attributes",
	  "variantAxes":["color","size"]}]
	}`)
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "nulls", Name: "nulls", EntityModel: raw}); err != nil {
		t.Fatal(err)
	}
	create := func(id string, data map[string]any) error {
		_, err := svc.CreateRecord(ctx, admin, "nulls", "products", id, data)
		return err
	}
	if err := create("n1", map[string]any{"sku": "S", "family": "apparel", "attributes": map[string]any{"color": "red", "size": "m"}}); err != nil {
		t.Fatal(err)
	}
	if err := create("n2", map[string]any{"sku": "S", "family": "apparel", "attributes": map[string]any{"color": "red", "size": "m"}}); err != nil {
		t.Fatalf("NULL tenant must not conflict: %v", err)
	}
	if err := create("n3", map[string]any{"sku": "S", "tenant_id": nil, "family": "apparel", "attributes": map[string]any{"color": "blue", "size": "l"}}); err != nil {
		t.Fatalf("explicit NULL tenant must not conflict: %v", err)
	}
	if err := create("t1", map[string]any{"sku": "S", "tenant_id": "acme", "family": "apparel", "attributes": map[string]any{"color": "red", "size": "m"}}); err != nil {
		t.Fatal(err)
	}
	if err := create("t2", map[string]any{"sku": "S", "tenant_id": "acme", "family": "apparel", "attributes": map[string]any{"color": "red", "size": "m"}}); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("same tenant sku: %v", err)
	}
	if err := create("t3", map[string]any{"sku": "S", "tenant_id": "other", "family": "apparel", "attributes": map[string]any{"color": "red", "size": "m"}}); err != nil {
		t.Fatalf("other tenant sku: %v", err)
	}

	_, err := svc.PatchRecord(ctx, admin, "nulls", "products", "t1", map[string]any{"attributes": map[string]any{"color": "blue"}}, 1)
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("patch dropping required size: %v", err)
	}
	_, err = svc.PatchRecord(ctx, admin, "nulls", "products", "t1", map[string]any{"attributes": map[string]any{"color": "blue", "size": "l"}}, 1)
	if err != nil {
		t.Fatalf("valid patch: %v", err)
	}
	_, err = svc.PatchRecord(ctx, admin, "nulls", "products", "t1", map[string]any{"attributes": map[string]any{"unknown": "x"}}, 2)
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("unknown attribute patch: %v", err)
	}
}
