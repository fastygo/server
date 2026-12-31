package tenanttest

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

// attributeDefaults follows the create cases in smarty-cab/entity e0feda9.
func attributeDefaults(t *testing.T, open func(*testing.T) ports.Store) {
	t.Helper()
	ctx := context.Background()
	st := open(t)
	t.Cleanup(func() { st.Close() })
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	schema := func(single bool) json.RawMessage {
		col := map[string]any{
			"name": "items",
			"fields": []any{
				map[string]any{"name": "kind", "type": "string", "nullable": true},
				map[string]any{"name": "details", "type": "json", "nullable": true},
			},
			"attributesField": "details",
			"attributeSets": []any{
				map[string]any{"name": "main", "attributes": []any{
					map[string]any{"name": "label", "type": "string"},
					map[string]any{"name": "active", "type": "boolean", "default": true},
					map[string]any{"name": "count", "type": "integer", "default": 0},
				}},
				map[string]any{"name": "plain", "attributes": []any{
					map[string]any{"name": "flag", "type": "boolean"},
				}},
				map[string]any{"name": "nullable", "attributes": []any{
					map[string]any{"name": "note", "type": "string", "nullable": true, "default": nil},
				}},
			},
			"attributeSetField": "kind",
		}
		if single {
			col["attributeSets"] = col["attributeSets"].([]any)[1:2]
			delete(col, "attributeSetField")
		}
		raw, err := json.Marshal(map[string]any{
			"$schema": "urn:smarty-cab:entity:3", "version": 3, "name": "attributeDefaults", "collections": []any{col},
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, ds := range []domain.Dataset{
		{ID: "attribute-defaults", Name: "attribute-defaults", EntityModel: schema(false)},
		{ID: "attribute-defaults-single", Name: "attribute-defaults-single", EntityModel: schema(true)},
	} {
		if _, err := svc.CreateDataset(ctx, admin, ds); err != nil {
			t.Fatal(err)
		}
	}
	defaults := map[string]any{"active": true, "count": float64(0)}
	cases := []struct {
		dataset string
		input   map[string]any
		want    map[string]any
	}{
		{"attribute-defaults", map[string]any{"kind": "main"}, map[string]any{"kind": "main", "details": defaults}},
		{"attribute-defaults", map[string]any{"kind": "main", "details": nil}, map[string]any{"kind": "main", "details": defaults}},
		{"attribute-defaults", map[string]any{"kind": "main", "details": map[string]any{}}, map[string]any{"kind": "main", "details": defaults}},
		{"attribute-defaults", map[string]any{"kind": "main", "details": map[string]any{"active": false}}, map[string]any{"kind": "main", "details": map[string]any{"active": false, "count": float64(0)}}},
		{"attribute-defaults", map[string]any{"kind": "plain"}, map[string]any{"kind": "plain"}},
		{"attribute-defaults", map[string]any{"kind": "plain", "details": nil}, map[string]any{"kind": "plain", "details": nil}},
		{"attribute-defaults", map[string]any{"kind": "plain", "details": map[string]any{}}, map[string]any{"kind": "plain", "details": map[string]any{}}},
		{"attribute-defaults", map[string]any{"kind": "plain", "details": map[string]any{"flag": true}}, map[string]any{"kind": "plain", "details": map[string]any{"flag": true}}},
		{"attribute-defaults-single", map[string]any{}, map[string]any{}},
		{"attribute-defaults-single", map[string]any{"details": nil}, map[string]any{"details": nil}},
		{"attribute-defaults", map[string]any{"kind": "nullable"}, map[string]any{"kind": "nullable", "details": map[string]any{"note": nil}}},
		{"attribute-defaults", map[string]any{"kind": "nullable", "details": nil}, map[string]any{"kind": "nullable", "details": map[string]any{"note": nil}}},
	}
	normalize := func(v map[string]any) map[string]any {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("AttributeDefaults%d", i), func(t *testing.T) {
			id := fmt.Sprintf("r%d", i)
			created, err := svc.CreateRecord(ctx, admin, tc.dataset, "items", id, tc.input)
			if err != nil {
				t.Fatal(err)
			}
			if got := normalize(created.Data); !reflect.DeepEqual(got, normalize(tc.want)) {
				t.Errorf("created %#v, want %#v", got, tc.want)
			}
			stored, err := svc.GetRecord(ctx, admin, tc.dataset, "items", id)
			if err != nil {
				t.Fatal(err)
			}
			if got := normalize(stored.Data); !reflect.DeepEqual(got, normalize(tc.want)) {
				t.Errorf("stored %#v, want %#v", got, tc.want)
			}
			patched, err := svc.PatchRecord(ctx, admin, tc.dataset, "items", id, map[string]any{"details": nil}, stored.Version)
			if err != nil {
				t.Fatal(err)
			}
			if v, ok := patched.Data["details"]; !ok || v != nil {
				t.Errorf("patch changed null attributes: %#v", patched.Data)
			}
		})
	}
}
