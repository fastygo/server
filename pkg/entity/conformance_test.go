package entity_test

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
)

func TestParseAndValidateAllowsOptionalSchema(t *testing.T) {
	raw, err := os.ReadFile("testdata/upstream/conformance/model.json")
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := entity.NewGate().ParseAndValidate(raw)
	if err != nil {
		t.Fatalf("expected optional $schema model to parse, got %v", err)
	}
	if _, ok := m.CollectionByName("forms"); !ok {
		t.Fatal("expected forms collection")
	}
	bad := json.RawMessage(`{"$schema":"urn:wrong:entity:3","version":3,"name":"x","collections":[{"name":"c","fields":[]}]}`)
	if _, _, err := entity.NewGate().ParseAndValidate(bad); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for wrong $schema, got %v", err)
	}
}

func portableJSONCases() (valid, invalid []string) {
	valid = []string{
		`{"id":9007199254740991,"title":"\"abc\": 1.0 \ud83c\udf3f","tags":[]}`,
		`{"neg":-9007199254740991,"zero":0,"ok":true,"nil":null}`,
	}
	invalid = []string{
		`{"a":1,"a":2}`,
		`{"id":1,"\u0069d":2}`,
		`{"n":-0}`,
		`{"n":1.0}`,
		`{"n":1e0}`,
		`{"n":9007199254740992}`,
		`{"s":"\ud800"}`,
		`{"s":"\udfff"}`,
		`{"a":1} {}`,
	}
	return valid, invalid
}

func TestParsePortableJSON(t *testing.T) {
	valid, invalid := portableJSONCases()
	for _, s := range valid {
		if _, err := entity.ParsePortableJSON([]byte(s)); err != nil {
			t.Fatalf("valid JSON rejected (%s): %v", s, err)
		}
	}
	for _, s := range invalid {
		if _, err := entity.ParsePortableJSON([]byte(s)); err == nil {
			t.Fatalf("invalid JSON accepted: %s", s)
		}
	}
}

func TestValidateRecordModeReadCreatePatch(t *testing.T) {
	raw, err := os.ReadFile("testdata/upstream/examples/cms.json")
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := entity.NewGate().ParseAndValidate(raw)
	if err != nil {
		t.Fatal(err)
	}

	readRec := map[string]any{
		"id":          "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		"version":     int64(1),
		"createdAt":   "2026-01-01T00:00:00Z",
		"updatedAt":   "2026-01-01T00:00:00Z",
		"slug":        "hello",
		"title":       "Hello",
		"bodyMd":      "World",
		"coverImage":  nil,
		"categoryId":  nil,
		"tags":        []any{},
		"status":      "draft",
		"featured":    false,
		"publishedAt": nil,
		"seo":         map[string]any{},
	}
	if _, err := m.ValidateRecordMode("posts", readRec, entity.ModeRead); err != nil {
		t.Fatalf("valid read record rejected: %v", err)
	}

	createRec := map[string]any{
		"slug":   "hello",
		"title":  "Hello",
		"bodyMd": "World",
	}
	out, err := m.ValidateRecordMode("posts", createRec, entity.ModeCreate)
	if err != nil {
		t.Fatalf("valid create record rejected: %v", err)
	}
	if out["status"] != "draft" {
		t.Fatalf("expected default status=draft, got %v", out["status"])
	}
	if out["categoryId"] != nil {
		t.Fatalf("expected nullable categoryId=nil, got %v", out["categoryId"])
	}
	if tags, ok := out["tags"].([]any); !ok || len(tags) != 0 {
		t.Fatalf("expected default tags=[], got %#v", out["tags"])
	}

	withSys := map[string]any{
		"slug":      "hello",
		"title":     "Hello",
		"bodyMd":    "World",
		"updatedAt": "2026-01-01T00:00:00Z",
	}
	if _, err := m.ValidateRecordMode("posts", withSys, entity.ModeCreate); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for system field on create, got %v", err)
	}

	dupTags := map[string]any{"tags": []any{"01ARZ3NDEKTSV4RRFFQ69G5FAV", "01ARZ3NDEKTSV4RRFFQ69G5FAV"}}
	if _, err := m.ValidateRecordMode("posts", dupTags, entity.ModePatch); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for duplicate manyToMany IDs, got %v", err)
	}
	if _, err := m.ValidateRecordMode("posts", map[string]any{"title": nil}, entity.ModePatch); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for null on non-nullable field, got %v", err)
	}
}

func TestValidateJSONSubschemaPatternsAndFormats(t *testing.T) {
	raw, err := os.ReadFile("testdata/upstream/examples/cabinets/smarthome-homelab.entity.json")
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := entity.NewGate().ParseAndValidate(raw)
	if err != nil {
		t.Fatal(err)
	}
	good := map[string]any{"ports": []any{map[string]any{"port": int64(80), "hostIp": "192.168.1.1"}}}
	if _, err := m.ValidateRecordMode("services", good, entity.ModePatch); err != nil {
		t.Fatalf("expected valid ipv4 config, got %v", err)
	}
	badIP := map[string]any{"ports": []any{map[string]any{"port": int64(80), "hostIp": "999.1.1.1"}}}
	if _, err := m.ValidateRecordMode("services", badIP, entity.ModePatch); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid ipv4, got %v", err)
	}
}
