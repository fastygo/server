package entity

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/fastygo/server/pkg/domain"
)

// RecordMode selects the Entity v3 record validation mode.
type RecordMode string

const (
	ModeRead   RecordMode = "read"
	ModeCreate RecordMode = "create"
	ModePatch  RecordMode = "patch"
)

var ulidRe = regexp.MustCompile("^[0-7][0-9A-HJKMNP-TV-Z]{25}$")

// ValidateRecordMode validates a record in Entity v3 read, create, or patch mode.
// On read, it returns data as validated; on create/patch, it returns the explicit wire values
// (with defaults, nullable nulls, empty manyToMany arrays, and attribute defaults applied on create).
func (m Model) ValidateRecordMode(collection string, data map[string]any, mode RecordMode) (map[string]any, error) {
	if mode != ModeRead && mode != ModeCreate && mode != ModePatch {
		return nil, invalid("expected read, create, or patch mode")
	}
	col, ok := m.CollectionByName(collection)
	if !ok {
		return nil, fmt.Errorf("%w: unknown collection %q", domain.ErrNotFound, collection)
	}
	if data == nil {
		return nil, invalid("record must be an object")
	}
	if err := CheckPortable(data); err != nil {
		return nil, err
	}

	colByName := make(map[string]Collection, len(m.Collections))
	for _, c := range m.Collections {
		colByName[c.Name] = c
	}

	validateID := func(targetName string, v any) error {
		target, exists := colByName[targetName]
		if !exists {
			return invalid("unknown target collection %q", targetName)
		}
		strategy := target.IDStrategy
		if strategy == "integer" {
			n, ok := toSafeInt64(v)
			if !ok || n <= 0 {
				return invalid("expected positive integer ID")
			}
			return nil
		}
		// Default/ulid strategy.
		s, ok := v.(string)
		if !ok || !ulidRe.MatchString(s) {
			return invalid("invalid ULID")
		}
		return nil
	}

	pending := make(map[string]any, len(data))
	for k, v := range data {
		pending[k] = v
	}

	if mode == ModeCreate && len(col.AttributeSets) > 0 && col.AttributeSetField != "" {
		var sel Field
		for _, f := range col.Fields {
			if f.Name == col.AttributeSetField {
				sel = f
				break
			}
		}
		selected, present := data[sel.Name]
		if !present && sel.HasDefault {
			selected = sel.Default
		}
		if selected == nil {
			return nil, invalid("attribute set must be selected")
		}
	}

	if mode == ModeRead {
		idVal, hasID := pending["id"]
		if !hasID {
			return nil, invalid("missing id")
		}
		delete(pending, "id")
		if err := validateID(collection, idVal); err != nil {
			return nil, err
		}
		if col.Versioned {
			verVal, hasVer := pending["version"]
			if !hasVer {
				return nil, invalid("missing version")
			}
			delete(pending, "version")
			n, ok := toSafeInt64(verVal)
			if !ok || n <= 0 {
				return nil, invalid("invalid version")
			}
		}
		if col.Timestamps {
			for _, key := range []string{"createdAt", "updatedAt"} {
				tsVal, hasTS := pending[key]
				if !hasTS {
					return nil, invalid("missing %s", key)
				}
				delete(pending, key)
				s, ok := tsVal.(string)
				if !ok || strings.ContainsRune(s, 0) || !timeOK("timestamp", s) {
					return nil, invalid("invalid %s", key)
				}
			}
		}
	}

	result := make(map[string]any, len(col.Fields))
	for _, f := range col.Fields {
		wireName := storedName(f)
		v, present := pending[wireName]
		if present {
			delete(pending, wireName)
		} else {
			if mode == ModePatch {
				continue
			}
			if mode == ModeRead || f.Required {
				return nil, invalid("missing field: %s", wireName)
			}
			if f.HasDefault {
				cp, err := deepCopyPortable(f.Default)
				if err != nil {
					return nil, err
				}
				v = cp
			} else if f.Type == "manyToMany" {
				v = []any{}
			} else if f.Nullable {
				v = nil
			} else {
				return nil, invalid("missing field without default: %s", wireName)
			}
		}

		if f.Type == "manyToMany" {
			list, err := normalizeManyToMany(wireName, v)
			if err != nil {
				return nil, err
			}
			seen := make(map[any]bool, len(list))
			for _, item := range list {
				if f.Target != "" {
					if err := validateID(f.Target, item); err != nil {
						return nil, err
					}
				}
				key := canonicalIDKey(item)
				if seen[key] {
					return nil, invalid("duplicate ID in %q", wireName)
				}
				seen[key] = true
			}
			v = list
		} else if f.Type == "belongsTo" {
			if v == nil {
				if !f.Nullable {
					return nil, invalid("field %q cannot be null", wireName)
				}
			} else if f.Target != "" {
				if err := validateID(f.Target, v); err != nil {
					return nil, err
				}
			} else if _, ok := v.(string); !ok {
				return nil, invalid("field %q expects belongsTo identifier", wireName)
			}
		} else {
			if err := validateScalarFieldValue(f, v); err != nil {
				return nil, err
			}
		}
		result[wireName] = v
	}

	if len(pending) > 0 {
		for k := range pending {
			return nil, invalid("unknown or system field %q in collection %q", k, collection)
		}
	}

	if err := validateAttributeValuesMode(col, result, mode); err != nil {
		return nil, err
	}

	if mode == ModeRead {
		return data, nil
	}
	return result, nil
}

func normalizeManyToMany(name string, v any) ([]any, error) {
	switch list := v.(type) {
	case []any:
		return list, nil
	case []string:
		out := make([]any, len(list))
		for i, s := range list {
			out[i] = s
		}
		return out, nil
	default:
		return nil, invalid("expected array for %q", name)
	}
}

func canonicalIDKey(v any) any {
	if n, ok := toSafeInt64(v); ok {
		return n
	}
	return v
}

func validateScalarFieldValue(f Field, v any) error {
	if v == nil {
		if f.Nullable {
			return nil
		}
		return invalid("field %q cannot be null", f.Name)
	}
	switch f.Type {
	case "json":
		return validateJSONSubschema(f.Schema, v)
	case "ulid":
		s, ok := v.(string)
		if !ok || !ulidRe.MatchString(s) {
			return invalid("field %q expects valid ULID", f.Name)
		}
		return nil
	case "boolean":
		if _, ok := v.(bool); !ok {
			return invalid("field %q expects boolean", f.Name)
		}
		return nil
	case "integer", "money":
		if _, isBool := v.(bool); isBool {
			return invalid("field %q expects integer", f.Name)
		}
		n, ok := toSafeInt64(v)
		if !ok {
			return invalid("field %q expects safe integer", f.Name)
		}
		if f.Minimum != nil && n < *f.Minimum {
			return invalid("field %q is below minimum", f.Name)
		}
		if f.Maximum != nil && n > *f.Maximum {
			return invalid("field %q is above maximum", f.Name)
		}
		return nil
	case "number":
		switch v.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			return nil
		default:
			if _, ok := toSafeInt64(v); ok {
				return nil
			}
			return invalid("field %q expects number", f.Name)
		}
	case "enum":
		s, ok := v.(string)
		if !ok || strings.ContainsRune(s, 0) {
			return invalid("enum field %q must be string", f.Name)
		}
		for _, allowed := range f.EnumValues() {
			if allowed == s {
				return nil
			}
		}
		return invalid("invalid enum value %q for %q", s, f.Name)
	case "decimal":
		s, ok := v.(string)
		if !ok || strings.ContainsRune(s, 0) {
			return invalid("field %q expects decimal string", f.Name)
		}
		if f.Precision > 0 {
			if !decimalOK(s, f.Precision, f.Scale) {
				return invalid("field %q expects decimal(%d,%d)", f.Name, f.Precision, f.Scale)
			}
		}
		return nil
	case "date", "datetime", "timestamp":
		s, ok := v.(string)
		if !ok || strings.ContainsRune(s, 0) || !timeOK(f.Type, s) {
			return invalid("field %q expects %s", f.Name, f.Type)
		}
		return nil
	case "string", "text":
		s, ok := v.(string)
		if !ok || strings.ContainsRune(s, 0) {
			return invalid("field %q expects text", f.Name)
		}
		n := utf8.RuneCountInString(s)
		if f.MinLength != nil && n < *f.MinLength {
			return invalid("field %q is shorter than minLength", f.Name)
		}
		if f.MaxLength != nil && n > *f.MaxLength {
			return invalid("field %q is longer than maxLength", f.Name)
		}
		return nil
	case "email", "url", "relation":
		s, ok := v.(string)
		if !ok || strings.ContainsRune(s, 0) {
			return invalid("field %q expects %s string", f.Name, f.Type)
		}
		return nil
	default:
		return invalid("unsupported scalar type %q", f.Type)
	}
}

func validateAttributeValuesMode(col Collection, data map[string]any, mode RecordMode) error {
	if len(col.AttributeSets) == 0 {
		return nil
	}
	holder := col.AttributesField
	raw, present := data[holder]
	if !present && mode == ModePatch {
		return nil
	}
	values, err := attributeObject(raw, present)
	if err != nil {
		return err
	}
	chosen, known, err := selectAttributes(col, data, mode == ModePatch)
	if err != nil {
		return err
	}
	for key, v := range values {
		a, ok := known[key]
		if !ok {
			return invalid("unknown attribute: %s", key)
		}
		if err := checkAttributeValue(a, v); err != nil {
			return err
		}
	}
	if chosen != nil && mode != ModePatch {
		filled := false
		for _, a := range chosen.Attributes {
			if _, ok := values[a.Name]; ok {
				continue
			}
			hasDef := a.Default != nil || a.nullDefault
			if !hasDef {
				if a.Required {
					return invalid("missing attribute: %s", a.Name)
				}
				continue
			}
			if mode == ModeCreate {
				cp, err := deepCopyPortable(a.Default)
				if err != nil {
					return err
				}
				values[a.Name] = cp
				filled = true
			}
		}
		if filled {
			data[holder] = values
		}
	}
	return nil
}
