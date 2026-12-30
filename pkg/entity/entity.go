package entity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/fastygo/server/pkg/domain"
)

const SchemaURI = "urn:smarty-cab:entity:3"

var nameRe = regexp.MustCompile(`^[a-z][a-zA-Z0-9_-]{0,63}$`)

var validFieldTypes = map[string]bool{
	"string":     true,
	"text":       true,
	"integer":    true,
	"number":     true,
	"boolean":    true,
	"date":       true,
	"datetime":   true,
	"timestamp":  true,
	"email":      true,
	"url":        true,
	"enum":       true,
	"json":       true,
	"relation":   true,
	"ulid":       true,
	"decimal":    true,
	"money":      true,
	"belongsTo":  true,
	"manyToMany": true,
}

// Model is the typed projection of an Entity v3 application schema.
type Model struct {
	Schema      string       `json:"$schema"`
	Version     int          `json:"version"`
	Name        string       `json:"name"`
	Collections []Collection `json:"collections"`
}

// Collection describes a schema-driven entity collection.
type Collection struct {
	Name   string  `json:"name"`
	PII    bool    `json:"pii,omitempty"`
	Fields []Field `json:"fields"`

	Indexes           []CollectionIndex `json:"-"`
	AttributeSets     []AttributeSet    `json:"attributeSets,omitempty"`
	AttributeSetField string            `json:"attributeSetField,omitempty"`
	AttributesField   string            `json:"attributesField,omitempty"`
	VariantAxes       []string          `json:"variantAxes,omitempty"`

	attributeBinding bool
}

// Field describes a single typed field inside a Collection.
type Field struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Required   bool     `json:"required,omitempty"`
	PII        bool     `json:"pii,omitempty"`
	Values     []string `json:"values,omitempty"`
	Options    []Option `json:"options,omitempty"`
	Unique     bool     `json:"-"`
	UniqueWith []string `json:"uniqueWith,omitempty"`
	ForeignKey string   `json:"-"`
}

// Option is an enum choice in the reference Entity v3 format.
type Option struct {
	Value string `json:"value"`
}

// EnumValues returns the accepted enum values from either values or options.
func (f Field) EnumValues() []string {
	if len(f.Values) > 0 {
		return f.Values
	}
	out := make([]string, 0, len(f.Options))
	for _, o := range f.Options {
		out = append(out, o.Value)
	}
	return out
}

// Gate performs fail-closed offline Entity v3 validation and canonical fingerprinting.
type Gate struct{}

func NewGate() Gate { return Gate{} }

// ParseAndValidate validates raw Entity v3 JSON and returns the parsed Model and 3:<sha256> fingerprint.
func (Gate) ParseAndValidate(raw json.RawMessage) (Model, string, error) {
	if len(raw) == 0 {
		return Model{}, "", fmt.Errorf("%w: empty entity model", domain.ErrValidation)
	}
	var m Model
	if err := json.Unmarshal(raw, &m); err != nil {
		return Model{}, "", fmt.Errorf("%w: invalid entity JSON: %v", domain.ErrValidation, err)
	}
	if m.Schema != SchemaURI || m.Version != 3 {
		return Model{}, "", fmt.Errorf("%w: expected $schema=%q and version=3", domain.ErrValidation, SchemaURI)
	}
	if strings.TrimSpace(m.Name) == "" {
		return Model{}, "", fmt.Errorf("%w: entity model name is required", domain.ErrValidation)
	}
	if len(m.Collections) == 0 {
		return Model{}, "", fmt.Errorf("%w: entity model requires at least one collection", domain.ErrValidation)
	}
	seenCols := make(map[string]bool, len(m.Collections))
	for _, col := range m.Collections {
		if !nameRe.MatchString(col.Name) {
			return Model{}, "", fmt.Errorf("%w: invalid collection name %q", domain.ErrValidation, col.Name)
		}
		if seenCols[col.Name] {
			return Model{}, "", fmt.Errorf("%w: duplicate collection %q", domain.ErrValidation, col.Name)
		}
		seenCols[col.Name] = true
		seenFields := make(map[string]bool, len(col.Fields))
		for _, f := range col.Fields {
			if !nameRe.MatchString(f.Name) {
				return Model{}, "", fmt.Errorf("%w: invalid field %q in %q", domain.ErrValidation, f.Name, col.Name)
			}
			if seenFields[f.Name] {
				return Model{}, "", fmt.Errorf("%w: duplicate field %q in %q", domain.ErrValidation, f.Name, col.Name)
			}
			seenFields[f.Name] = true
			if !validFieldTypes[f.Type] {
				return Model{}, "", fmt.Errorf("%w: unsupported field type %q", domain.ErrValidation, f.Type)
			}
			if f.Type == "enum" {
				vals := f.EnumValues()
				if len(vals) == 0 {
					return Model{}, "", fmt.Errorf("%w: enum field %q requires values", domain.ErrValidation, f.Name)
				}
				seen := map[string]bool{}
				for _, v := range vals {
					if seen[v] {
						return Model{}, "", fmt.Errorf("%w: duplicate enum value %q in %q", domain.ErrValidation, v, f.Name)
					}
					seen[v] = true
				}
			}
		}
	}
	if err := markAttributeBindings(raw, &m); err != nil {
		return Model{}, "", err
	}
	for _, col := range m.Collections {
		if err := validatePIM(col); err != nil {
			return Model{}, "", err
		}
	}
	fp, err := FingerprintV3(m)
	if err != nil {
		return Model{}, "", err
	}
	return m, fp, nil
}

// FingerprintV3 computes a canonical, order-independent 3:<sha256> digest of the structural model.
func FingerprintV3(m Model) (string, error) {
	cols := make([]Collection, len(m.Collections))
	copy(cols, m.Collections)
	sort.Slice(cols, func(i, j int) bool { return cols[i].Name < cols[j].Name })
	for i := range cols {
		fields := make([]Field, len(cols[i].Fields))
		copy(fields, cols[i].Fields)
		sort.Slice(fields, func(a, b int) bool { return fields[a].Name < fields[b].Name })
		cols[i].Fields = fields
	}
	canonical := struct {
		Schema      string       `json:"$schema"`
		Version     int          `json:"version"`
		Collections []Collection `json:"collections"`
	}{
		Schema:      m.Schema,
		Version:     m.Version,
		Collections: cols,
	}
	b, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "3:" + hex.EncodeToString(sum[:]), nil
}

// CollectionByName looks up a collection definition inside the Model.
func (m Model) CollectionByName(name string) (Collection, bool) {
	for _, c := range m.Collections {
		if c.Name == name {
			return c, true
		}
	}
	return Collection{}, false
}

// ValidateRecord enforces required fields, unknown-field rejection, and enum/type constraints.
func (m Model) ValidateRecord(collection string, data map[string]any, isPatch bool) error {
	col, ok := m.CollectionByName(collection)
	if !ok {
		return fmt.Errorf("%w: unknown collection %q", domain.ErrNotFound, collection)
	}
	fieldMap := make(map[string]Field, len(col.Fields))
	for _, f := range col.Fields {
		fieldMap[f.Name] = f
		if f.ForeignKey != "" {
			fieldMap[f.ForeignKey] = f
		}
	}
	for k, v := range data {
		f, exists := fieldMap[k]
		if !exists {
			return fmt.Errorf("%w: unknown field %q in collection %q", domain.ErrValidation, k, collection)
		}
		if v == nil {
			if f.Required {
				return fmt.Errorf("%w: field %q cannot be null", domain.ErrValidation, k)
			}
			continue
		}
		if f.Type == "enum" {
			sv, ok := v.(string)
			if !ok {
				return fmt.Errorf("%w: enum field %q must be string", domain.ErrValidation, k)
			}
			matched := false
			for _, allowed := range f.EnumValues() {
				if allowed == sv {
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("%w: invalid enum value %q for %q", domain.ErrValidation, sv, k)
			}
		} else if err := validateFieldType(k, f.Type, v); err != nil {
			return err
		}
	}
	if _, err := m.PrepareAttributes(collection, data, isPatch); err != nil {
		return err
	}
	if !isPatch {
		for _, f := range col.Fields {
			if f.Required {
				v, present := data[f.Name]
				if !present || v == nil {
					return fmt.Errorf("%w: required field %q missing in %q", domain.ErrValidation, f.Name, collection)
				}
				if sv, ok := v.(string); ok && strings.TrimSpace(sv) == "" {
					return fmt.Errorf("%w: required field %q cannot be empty", domain.ErrValidation, f.Name)
				}
			}
		}
	}
	return nil
}

// IsPII reports whether the field holds personal data.
func (f Field) IsPII() bool { return f.PII || f.Type == "email" }

// HasPII reports whether the collection or any of its fields is personal data.
func (c Collection) HasPII() bool {
	if c.PII {
		return true
	}
	for _, f := range c.Fields {
		if f.IsPII() {
			return true
		}
	}
	return false
}

// FieldByName looks up a field definition inside the Collection.
func (c Collection) FieldByName(name string) (Field, bool) {
	for _, f := range c.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

// StripPII returns a copy of data with PII-marked fields removed.
func (c Collection) StripPII(data map[string]any) map[string]any {
	piiFields := make(map[string]bool)
	for _, f := range c.Fields {
		if f.IsPII() {
			piiFields[f.Name] = true
		}
	}
	out := make(map[string]any, len(data))
	for k, v := range data {
		if piiFields[k] {
			continue
		}
		out[k] = v
	}
	return out
}

func validateFieldType(name, fieldType string, val any) error {
	switch fieldType {
	case "string", "text", "email", "url", "ulid", "date", "datetime", "timestamp", "relation", "decimal", "belongsTo":
		if _, ok := val.(string); !ok {
			return fmt.Errorf("%w: field %q expects %s, got %T", domain.ErrValidation, name, fieldType, val)
		}
	case "boolean":
		if _, ok := val.(bool); !ok {
			return fmt.Errorf("%w: field %q expects boolean, got %T", domain.ErrValidation, name, val)
		}
	case "manyToMany":
		switch val.(type) {
		case []any, []string:
			return nil
		}
		return fmt.Errorf("%w: field %q expects manyToMany list, got %T", domain.ErrValidation, name, val)
	case "integer", "money":
		switch n := val.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			return nil
		case float64:
			if n != float64(int64(n)) {
				return fmt.Errorf("%w: field %q expects integer, got %v", domain.ErrValidation, name, val)
			}
			return nil
		case json.Number:
			if _, err := n.Int64(); err != nil {
				return fmt.Errorf("%w: field %q expects integer, got %v", domain.ErrValidation, name, val)
			}
			return nil
		default:
			return fmt.Errorf("%w: field %q expects integer, got %T", domain.ErrValidation, name, val)
		}
	case "number":
		switch val.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
			return nil
		default:
			return fmt.Errorf("%w: field %q expects number, got %T", domain.ErrValidation, name, val)
		}
	case "json":
		return nil
	}
	return nil
}
