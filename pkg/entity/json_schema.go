package entity

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Portable string constraints from fastygo/entity v3/json-constraints.json.
var allowedJSONPatterns = map[string]*regexp.Regexp{
	"^([01][0-9]|2[0-3]):[0-5][0-9]$": regexp.MustCompile("^([01][0-9]|2[0-3]):[0-5][0-9]$"),
	"^[A-Z]{2}$":                      regexp.MustCompile("^[A-Z]{2}$"),
	"^[A-Z]{3}$":                      regexp.MustCompile("^[A-Z]{3}$"),
	"^[0-9]+$":                        regexp.MustCompile("^[0-9]+$"),
	"^[a-z0-9]+(-[a-z0-9]+)*$":        regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$"),
}

var allowedJSONFormats = map[string]*regexp.Regexp{
	"ipv4": regexp.MustCompile("^((25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])\\.){3}(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])$"),
}

// validateJSONSubschema validates a JSON value against an Entity v3 closed JSON sub-schema.
func validateJSONSubschema(schema map[string]any, val any) error {
	return validateJSONSubschemaDepth(schema, val, 0)
}

func validateJSONSubschemaDepth(schema map[string]any, val any, depth int) error {
	if len(schema) == 0 {
		return nil
	}
	switch val.(type) {
	case []any, map[string]any:
		if depth >= maxPortableDepth {
			return invalid("portable JSON nesting exceeds %d", maxPortableDepth)
		}
	}
	if rawType, ok := schema["type"]; ok {
		if err := checkJSONType(rawType, val); err != nil {
			return err
		}
	}
	if rawEnum, ok := schema["enum"]; ok {
		list, _ := rawEnum.([]any)
		matched := false
		for _, allowed := range list {
			eq, err := portableEqual(val, allowed, 0)
			if err != nil {
				return err
			}
			if eq {
				matched = true
				break
			}
		}
		if !matched {
			return invalid("JSON value is not in enum")
		}
	}
	switch x := val.(type) {
	case string:
		n := utf8.RuneCountInString(x)
		if minL, ok := schemaInt(schema, "minLength"); ok && n < minL {
			return invalid("JSON string shorter than minLength")
		}
		if maxL, ok := schemaInt(schema, "maxLength"); ok && n > maxL {
			return invalid("JSON string longer than maxLength")
		}
		if pat, ok := schema["pattern"].(string); ok {
			if strings.ContainsAny(x, "\r\n") {
				return invalid("JSON string contains newline")
			}
			re, ok := allowedJSONPatterns[pat]
			if !ok {
				var err error
				re, err = regexp.Compile(pat)
				if err != nil {
					return invalid("invalid JSON pattern %q", pat)
				}
			}
			if !re.MatchString(x) {
				return invalid("JSON string does not match pattern %q", pat)
			}
		}
		if format, ok := schema["format"].(string); ok {
			if strings.ContainsAny(x, "\r\n") {
				return invalid("JSON string contains newline")
			}
			re, ok := allowedJSONFormats[format]
			if !ok {
				return invalid("unsupported JSON format %q", format)
			}
			if !re.MatchString(x) {
				return invalid("JSON string does not match format %q", format)
			}
		}
	case []any:
		if minI, ok := schemaInt(schema, "minItems"); ok && len(x) < minI {
			return invalid("JSON array shorter than minItems")
		}
		if maxI, ok := schemaInt(schema, "maxItems"); ok && len(x) > maxI {
			return invalid("JSON array longer than maxItems")
		}
		if items, ok := schema["items"].(map[string]any); ok {
			for _, elem := range x {
				if err := validateJSONSubschemaDepth(items, elem, depth+1); err != nil {
					return err
				}
			}
		}
	case map[string]any:
		if reqRaw, ok := schema["required"].([]any); ok {
			for _, r := range reqRaw {
				if key, ok := r.(string); ok {
					if _, present := x[key]; !present {
						return invalid("JSON object missing required property %q", key)
					}
				}
			}
		}
		props, _ := schema["properties"].(map[string]any)
		addProps, hasAddProps := schema["additionalProperties"].(bool)
		for k, v := range x {
			if props != nil {
				if propSchema, exists := props[k]; exists {
					if ps, ok := propSchema.(map[string]any); ok {
						if err := validateJSONSubschemaDepth(ps, v, depth+1); err != nil {
							return err
						}
					}
					continue
				}
			}
			if hasAddProps && !addProps {
				return invalid("JSON object has disallowed additional property %q", k)
			}
		}
	default:
		if iv, ok := toSafeInt64(val); ok {
			if minV, ok := schemaInt64(schema, "minimum"); ok && iv < minV {
				return invalid("JSON integer below minimum")
			}
			if maxV, ok := schemaInt64(schema, "maximum"); ok && iv > maxV {
				return invalid("JSON integer above maximum")
			}
		}
	}
	return nil
}

func checkJSONType(rawType any, val any) error {
	switch t := rawType.(type) {
	case string:
		if matchesJSONType(t, val) {
			return nil
		}
		return invalid("JSON value does not match type %q", t)
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && matchesJSONType(s, val) {
				return nil
			}
		}
		return invalid("JSON value does not match allowed types")
	default:
		return invalid("invalid JSON schema type")
	}
}

func matchesJSONType(t string, val any) bool {
	switch t {
	case "null":
		return val == nil
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "integer":
		if _, isBool := val.(bool); isBool {
			return false
		}
		_, ok := toSafeInt64(val)
		return ok
	case "number":
		if _, isBool := val.(bool); isBool {
			return false
		}
		_, ok := toSafeInt64(val)
		return ok
	case "array":
		_, ok := val.([]any)
		return ok
	case "object":
		_, ok := val.(map[string]any)
		return ok
	default:
		return false
	}
}

func schemaInt(s map[string]any, key string) (int, bool) {
	v, ok := s[key]
	if !ok {
		return 0, false
	}
	n, ok := toSafeInt64(v)
	return int(n), ok
}

func schemaInt64(s map[string]any, key string) (int64, bool) {
	v, ok := s[key]
	if !ok {
		return 0, false
	}
	return toSafeInt64(v)
}
