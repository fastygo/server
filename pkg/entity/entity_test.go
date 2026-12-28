package entity_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
)

func TestGateAndDeterministicFingerprint(t *testing.T) {
	rawA := json.RawMessage(`{
		"$schema":"urn:smarty-cab:entity:3",
		"version":3,
		"name":"demo",
		"collections":[
			{"name":"items","fields":[{"name":"title","type":"string","required":true},{"name":"status","type":"enum","values":["open","closed"]}]},
			{"name":"people","fields":[{"name":"email","type":"email","pii":true},{"name":"name","type":"string","required":true}]}
		]
	}`)
	rawB := json.RawMessage(`{
		"$schema":"urn:smarty-cab:entity:3",
		"version":3,
		"name":"demo-reordered",
		"collections":[
			{"name":"people","fields":[{"name":"name","type":"string","required":true},{"name":"email","type":"email","pii":true}]},
			{"name":"items","fields":[{"name":"status","type":"enum","values":["open","closed"]},{"name":"title","type":"string","required":true}]}
		]
	}`)

	gate := entity.NewGate()
	modelA, fpA, err := gate.ParseAndValidate(rawA)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_, fpB, err := gate.ParseAndValidate(rawB)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fpA != fpB {
		t.Fatalf("fingerprint must be order-independent: %s != %s", fpA, fpB)
	}

	if err := modelA.ValidateRecord("items", map[string]any{"title": "Task 1", "status": "open"}, false); err != nil {
		t.Fatalf("expected valid record, got %v", err)
	}
	if err := modelA.ValidateRecord("items", map[string]any{"title": "Task 1", "status": "bad"}, false); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid enum, got %v", err)
	}
	if err := modelA.ValidateRecord("items", map[string]any{"extra": 1}, true); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for unknown field, got %v", err)
	}

	people, _ := modelA.CollectionByName("people")
	stripped := people.StripPII(map[string]any{"name": "Alex", "email": "a@example.com"})
	if _, hasEmail := stripped["email"]; hasEmail {
		t.Fatalf("expected email PII field to be stripped")
	}
}
