package entity

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
)

func TestDollarPrefixedWireNamesRejected(t *testing.T) {
	model := func(field string) json.RawMessage {
		return json.RawMessage(`{"version":3,"name":"app","collections":[{"name":"items","fields":[` + field + `]}]}`)
	}
	for _, field := range []string{
		`{"name":"$createdAt","type":"string"}`,
		`{"name":"$updatedAt","type":"string"}`,
		`{"name":"owner","type":"belongsTo","foreignKey":"$createdAt","target":"items"}`,
		`{"name":"owner","type":"belongsTo","foreignKey":"$updatedAt","target":"items"}`,
		`{"name":"owner","type":"belongsTo","foreignKey":"$other","target":"items"}`,
	} {
		if _, _, err := NewGate().ParseAndValidate(model(field)); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("%s: expected ErrValidation, got %v", field, err)
		}
	}
	for _, field := range []string{
		`{"name":"createdAt","type":"string"}`,
		`{"name":"updatedAt","type":"string"}`,
		`{"name":"owner","type":"belongsTo","foreignKey":"ownerId","target":"items"}`,
	} {
		if _, _, err := NewGate().ParseAndValidate(model(field)); err != nil {
			t.Fatalf("%s: unexpected error %v", field, err)
		}
	}
}
