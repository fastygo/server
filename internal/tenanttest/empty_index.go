package tenanttest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

func emptyUniqueWith(t *testing.T, open func(*testing.T) ports.Store) {
	t.Helper()
	ctx := context.Background()
	st := open(t)
	t.Cleanup(func() { st.Close() })
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	raw := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"empty","collections":[{"name":"items","fields":[{"name":"code","type":"string","uniqueWith":["tenant_id"]},{"name":"tenant_id","type":"string"}]}]}`)
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "empty-pim", Name: "empty-pim", EntityModel: raw}); err != nil {
		t.Fatal(err)
	}
	create := func(id string, data map[string]any) error {
		_, err := svc.CreateRecord(ctx, admin, "empty-pim", "items", id, data)
		return err
	}
	for i, data := range []map[string]any{
		{"code": "", "tenant_id": nil},
		{"code": "", "tenant_id": nil},
		{"code": nil, "tenant_id": ""},
		{"code": nil, "tenant_id": ""},
		{"code": ""},
		{"code": ""},
		{"tenant_id": ""},
		{"tenant_id": ""},
	} {
		if err := create("absent"+string(rune('a'+i)), data); err != nil {
			t.Fatalf("null or missing key part %d: %v", i, err)
		}
	}
	if err := create("first", map[string]any{"code": "", "tenant_id": ""}); err != nil {
		t.Fatal(err)
	}
	if err := create("second", map[string]any{"code": "", "tenant_id": ""}); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("uniqueWith duplicate empty strings: %v", err)
	}
	if err := create("third", map[string]any{"code": "x", "tenant_id": ""}); err != nil {
		t.Fatal(err)
	}
	if err := create("fourth", map[string]any{"code": "x", "tenant_id": ""}); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("uniqueWith duplicate empty tenant: %v", err)
	}
	if _, err := svc.PatchRecord(ctx, admin, "empty-pim", "items", "third", map[string]any{"code": ""}, 1); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("uniqueWith patch to duplicate empty string: %v", err)
	}
}
