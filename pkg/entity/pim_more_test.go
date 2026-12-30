package entity_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/fastygo/server/pkg/entity"
)

func TestFleetUniqueWithIndexNames(t *testing.T) {
	raw, err := os.ReadFile("testdata/upstream/examples/pim/fleet.entity.json")
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := entity.NewGate().ParseAndValidate(raw)
	if err != nil {
		t.Fatal(err)
	}
	units, _ := m.CollectionByName("units")
	idx := units.UniqueWithIndexes()
	if len(idx) != 1 || idx[0].Name != "entity_idx_682eb1101c6f991f2fa2aa02" {
		t.Fatalf("units index: %+v", idx)
	}
	slots, _ := m.CollectionByName("serviceSlots")
	idx = slots.UniqueWithIndexes()
	if len(idx) != 1 || idx[0].Name != "entity_idx_978e77d45deea3b8cddd2890" {
		t.Fatalf("serviceSlots index: %+v", idx)
	}
	if len(slots.VariantAxes) != 1 || slots.VariantAxes[0] != "bay" {
		t.Fatalf("axes: %v", slots.VariantAxes)
	}
}

func TestSchemaWithoutPIMKeysHasNoUniqueWithIndexes(t *testing.T) {
	raw := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"demo","collections":[{"name":"items","fields":[{"name":"title","type":"string","required":true,"unique":true}]}]}`)
	m, fp, err := entity.NewGate().ParseAndValidate(raw)
	if err != nil {
		t.Fatal(err)
	}
	if fp == "" {
		t.Fatal("empty fingerprint")
	}
	col, _ := m.CollectionByName("items")
	if len(col.UniqueWithIndexes()) != 0 || len(col.VariantAxes) != 0 || len(col.AttributeSets) != 0 {
		t.Fatalf("unexpected PIM metadata: %+v", col)
	}
}
