package entity_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
)

type fpFile struct {
	Models []struct {
		Model       string `json:"model"`
		Fingerprint string `json:"fingerprint"`
	} `json:"models"`
	StarterHoreca struct {
		Fingerprint string `json:"fingerprint"`
	} `json:"starterHoreca"`
}

func TestReferenceFingerprintsMatchUpstream(t *testing.T) {
	var frozen fpFile
	readJSON(t, "testdata/upstream/frozen-fingerprints.json", &frozen)
	if frozen.StarterHoreca.Fingerprint != "3:2fff89856e0c7d3fabce533a31b13343d0669348fb44c9bf4a4857baaacddc0d" {
		t.Fatalf("starter-horeca frozen fingerprint changed upstream: %s", frozen.StarterHoreca.Fingerprint)
	}
	for _, c := range frozen.Models {
		raw, err := os.ReadFile(filepath.Join("testdata/upstream", upstreamPath(c.Model)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := entity.ReferenceFingerprintV3(raw)
		if err != nil {
			t.Fatalf("%s: %v", c.Model, err)
		}
		if got != c.Fingerprint {
			t.Errorf("%s: got %s want %s", c.Model, got, c.Fingerprint)
		}
	}
	var pim fpFile
	readJSON(t, "testdata/upstream/pim-fingerprints.json", &pim)
	for _, c := range pim.Models {
		raw, err := os.ReadFile(filepath.Join("testdata/upstream", upstreamPath(c.Model)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := entity.ReferenceFingerprintV3(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.Fingerprint {
			t.Errorf("%s: got %s want %s", c.Model, got, c.Fingerprint)
		}
		if _, _, err := entity.NewGate().ParseAndValidate(raw); err != nil {
			t.Errorf("parse %s: %v", c.Model, err)
		}
	}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

func TestStoredFingerprintIgnoresAbsentPIMKeys(t *testing.T) {
	base := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"demo","collections":[{"name":"items","fields":[{"name":"title","type":"string","required":true,"unique":true}]}]}`)
	empty := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"demo","collections":[{"name":"items","fields":[{"name":"title","type":"string","required":true,"unique":true,"uniqueWith":[]}],"attributeSets":[],"variantAxes":[]}]}`)
	_, a, err := entity.NewGate().ParseAndValidate(base)
	if err != nil {
		t.Fatal(err)
	}
	_, b, err := entity.NewGate().ParseAndValidate(empty)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("empty PIM keys changed stored fingerprint: %s != %s", a, b)
	}
	with := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"demo","collections":[{"name":"items","fields":[{"name":"sku","type":"string","uniqueWith":["tenant"]},{"name":"tenant","type":"string"}]}]}`)
	_, c, err := entity.NewGate().ParseAndValidate(with)
	if err != nil {
		t.Fatal(err)
	}
	if c == a {
		t.Fatal("uniqueWith did not change stored fingerprint")
	}
}

func TestPIMSchemaRejections(t *testing.T) {
	catalog, err := os.ReadFile("testdata/upstream/examples/pim/catalog.entity.json")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		edit func(map[string]any)
	}{
		{"missing uniqueWith field", func(d map[string]any) { field(d, "sku")["uniqueWith"] = []any{"missing"} }},
		{"self uniqueWith", func(d map[string]any) { field(d, "sku")["uniqueWith"] = []any{"sku"} }},
		{"json uniqueWith", func(d map[string]any) { field(d, "sku")["uniqueWith"] = []any{"attributes"} }},
		{"unique and uniqueWith", func(d map[string]any) { field(d, "sku")["unique"] = true }},
		{"unknown axis", func(d map[string]any) { products(d)["variantAxes"] = []any{"missing"} }},
		{"duplicate axis", func(d map[string]any) { products(d)["variantAxes"] = []any{"color", "color"} }},
	}
	for _, tc := range cases {
		var doc map[string]any
		if err := json.Unmarshal(catalog, &doc); err != nil {
			t.Fatal(err)
		}
		tc.edit(doc)
		raw, _ := json.Marshal(doc)
		if _, _, err := entity.NewGate().ParseAndValidate(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func products(d map[string]any) map[string]any {
	return d["collections"].([]any)[0].(map[string]any)
}
func field(d map[string]any, name string) map[string]any {
	for _, f := range products(d)["fields"].([]any) {
		fm := f.(map[string]any)
		if fm["name"] == name {
			return fm
		}
	}
	panic(name)
}

func TestAttributeRecordValidation(t *testing.T) {
	raw, err := os.ReadFile("testdata/upstream/examples/pim/catalog.entity.json")
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := entity.NewGate().ParseAndValidate(raw)
	if err != nil {
		t.Fatal(err)
	}
	good := map[string]any{"tenantId": "01ARZ3NDEKTSV4RRFFQ69G5FAV", "sku": "A-1", "title": "Shirt", "family": "apparel", "attributes": map[string]any{"color": "red", "size": "m"}}
	if err := m.ValidateRecord("products", good, false); err != nil {
		t.Fatal(err)
	}
	bad := []map[string]any{
		{"tenantId": "t", "sku": "A-1", "title": "Shirt", "family": "apparel", "attributes": map[string]any{"color": "red"}},
		{"tenantId": "t", "sku": "A-1", "title": "Shirt", "family": "apparel", "attributes": map[string]any{"color": "green", "size": "m"}},
		{"tenantId": "t", "sku": "A-1", "title": "Shirt", "family": "apparel", "attributes": map[string]any{"color": "red", "size": "m", "weightKg": "1.000"}},
		{"tenantId": "t", "sku": "A-1", "title": "Shirt", "family": "unknown", "attributes": map[string]any{"color": "red", "size": "m"}},
	}
	for i, rec := range bad {
		if err := m.ValidateRecord("products", rec, false); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("bad %d: %v", i, err)
		}
	}
	if err := m.ValidateRecord("products", map[string]any{"attributes": map[string]any{"color": "blue"}}, true); err != nil {
		t.Fatal(err)
	}
	if err := m.ValidateRecord("products", map[string]any{"attributes": map[string]any{"color": "green"}}, true); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("patch bad enum: %v", err)
	}
	col, _ := m.CollectionByName("products")
	if len(col.VariantAxes) != 2 || col.VariantAxes[0] != "color" || col.VariantAxes[1] != "size" {
		t.Fatalf("variant axes: %v", col.VariantAxes)
	}
	idx := col.UniqueWithIndexes()
	if len(idx) != 1 || idx[0].Name != "entity_idx_a670f98cce2b82f47aede1d5" {
		t.Fatalf("uniqueWith index: %+v", idx)
	}
	if len(idx[0].Fields) != 2 || idx[0].Fields[0] != "sku" || idx[0].Fields[1] != "tenantId" {
		t.Fatalf("uniqueWith fields: %v", idx[0].Fields)
	}
}

func upstreamPath(model string) string {
	model = strings.Replace(model, "examples/v3/", "examples/", 1)
	model = strings.Replace(model, "v3/conformance/", "conformance/", 1)
	return model
}
