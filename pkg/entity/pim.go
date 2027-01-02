package entity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fastygo/server/pkg/domain"
)

var upstreamNameRe = regexp.MustCompile("^[a-z][A-Za-z0-9]{0,39}$")

var scalarAttributeTypes = map[string]bool{
	"string": true, "text": true, "integer": true, "decimal": true, "money": true,
	"boolean": true, "date": true, "datetime": true, "timestamp": true, "enum": true,
}

// AttributeSet is a named set of typed attributes stored in a collection's attributes field.
type AttributeSet struct {
	Name       string      `json:"name"`
	Title      string      `json:"title,omitempty"`
	Attributes []Attribute `json:"attributes"`
}

// Attribute is one typed attribute of an attribute set.
type Attribute struct {
	Name      string   `json:"name"`
	Title     string   `json:"title,omitempty"`
	Type      string   `json:"type"`
	Required  bool     `json:"required,omitempty"`
	Nullable  bool     `json:"nullable,omitempty"`
	Default   any      `json:"default,omitempty"`
	Format    string   `json:"format,omitempty"`
	MinLength *int     `json:"minLength,omitempty"`
	MaxLength *int     `json:"maxLength,omitempty"`
	Minimum   *int64   `json:"minimum,omitempty"`
	Maximum   *int64   `json:"maximum,omitempty"`
	Precision int      `json:"precision,omitempty"`
	Scale     int      `json:"scale,omitempty"`
	Currency  string   `json:"currency,omitempty"`
	Options   []Option `json:"options,omitempty"`
	Values    []string `json:"values,omitempty"`

	nullDefault bool
}

// CollectionIndex is an index declared on a collection in the Entity v3 document.
type CollectionIndex struct {
	Fields []string `json:"fields"`
	Unique bool     `json:"unique,omitempty"`
}

func (a Attribute) enumValues() []string {
	if len(a.Values) > 0 {
		return a.Values
	}
	out := make([]string, 0, len(a.Options))
	for _, o := range a.Options {
		out = append(out, o.Value)
	}
	return out
}

// UnmarshalJSON records an explicit null default, which differs from an absent default.
func (a *Attribute) UnmarshalJSON(raw []byte) error {
	type plain Attribute
	if err := json.Unmarshal(raw, (*plain)(a)); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	_, declared := fields["default"]
	a.nullDefault = declared && a.Default == nil
	return nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{domain.ErrValidation}, args...)...)
}

func validatePIM(col Collection) error {
	fields := map[string]Field{}
	stored := map[string]Field{}
	for _, f := range col.Fields {
		fields[f.Name] = f
		key := f.Name
		if f.ForeignKey != "" {
			key = f.ForeignKey
		}
		stored[key] = f
	}

	indexed := map[string]bool{}
	for _, f := range col.Fields {
		if f.Unique {
			indexed[f.Name] = true
		}
	}
	for _, f := range col.Fields {
		if len(f.UniqueWith) == 0 {
			continue
		}
		if f.Type == "json" || f.Type == "manyToMany" {
			return invalid("uniqueWith is not allowed on %s field %q in %q", f.Type, f.Name, col.Name)
		}
		if f.Unique {
			return invalid("uniqueWith on a unique field %q in %q", f.Name, col.Name)
		}
		seen := map[string]bool{}
		key := []string{f.Name}
		for _, name := range f.UniqueWith {
			if seen[name] {
				return invalid("duplicate uniqueWith field %q on %q in %q", name, f.Name, col.Name)
			}
			seen[name] = true
			target, ok := fields[name]
			if !ok {
				target, ok = stored[name]
			}
			self := name == f.Name || (f.ForeignKey != "" && name == f.ForeignKey)
			if self || !ok || target.Type == "json" || target.Type == "manyToMany" {
				return invalid("invalid uniqueWith field %q on %q in %q", name, f.Name, col.Name)
			}
			key = append(key, name)
		}
		joined := strings.Join(key, "\x00")
		if indexed[joined] {
			return invalid("duplicate index on %q: %v", col.Name, key)
		}
		indexed[joined] = true
	}
	for _, idx := range col.Indexes {
		joined := strings.Join(idx.Fields, "\x00")
		if indexed[joined] {
			return invalid("duplicate index on %q: %v", col.Name, idx.Fields)
		}
		indexed[joined] = true
	}

	if len(col.AttributeSets) == 0 {
		if col.AttributeSetField != "" || col.AttributesField != "" || col.attributeBinding {
			return invalid("attribute binding without attributeSets on %q", col.Name)
		}
	} else {
		if col.AttributesField == "" {
			return invalid("attributeSets require attributesField on %q", col.Name)
		}
		holder, ok := fields[col.AttributesField]
		if !ok || holder.Type != "json" {
			return invalid("attributesField must be a json field on %q", col.Name)
		}
		if col.AttributeSetField != "" {
			sel, ok := fields[col.AttributeSetField]
			if !ok || (sel.Type != "string" && sel.Type != "enum") {
				return invalid("attributeSetField must be a string or enum field on %q", col.Name)
			}
		} else if len(col.AttributeSets) != 1 {
			return invalid("several attributeSets require attributeSetField on %q", col.Name)
		}
	}

	setNames := map[string]bool{}
	declared := map[string]string{}
	for _, set := range col.AttributeSets {
		if !upstreamNameRe.MatchString(set.Name) || setNames[set.Name] {
			return invalid("duplicate or invalid attribute set on %q: %q", col.Name, set.Name)
		}
		setNames[set.Name] = true
		local := map[string]bool{}
		for _, a := range set.Attributes {
			if !upstreamNameRe.MatchString(a.Name) || local[a.Name] {
				return invalid("duplicate or invalid attribute %q in %q", a.Name, set.Name)
			}
			local[a.Name] = true
			if !scalarAttributeTypes[a.Type] {
				return invalid("unsupported attribute type %q", a.Type)
			}
			if err := checkAttributeSchema(a); err != nil {
				return err
			}
			shape := attributeShape(a)
			if prev, ok := declared[a.Name]; ok && prev != shape {
				return invalid("attribute %q differs between sets on %q", a.Name, col.Name)
			}
			declared[a.Name] = shape
		}
	}

	seenAxis := map[string]bool{}
	for _, axis := range col.VariantAxes {
		if seenAxis[axis] {
			return invalid("duplicate variant axis on %q", col.Name)
		}
		seenAxis[axis] = true
		if f, ok := fields[axis]; ok {
			_, attr := declared[axis]
			if attr || f.Type == "json" || f.Type == "manyToMany" {
				return invalid("invalid variant axis %q on %q", axis, col.Name)
			}
			continue
		}
		if _, ok := declared[axis]; !ok {
			return invalid("unknown variant axis %q on %q", axis, col.Name)
		}
	}
	return nil
}

func checkAttributeSchema(a Attribute) error {
	if a.Required && (a.Default != nil || a.nullDefault) {
		return invalid("required attribute %q cannot have a default", a.Name)
	}
	if a.Type == "enum" {
		vals := a.enumValues()
		if len(vals) == 0 {
			return invalid("enum attribute %q requires options", a.Name)
		}
		seen := map[string]bool{}
		for _, v := range vals {
			if v == "" || strings.ContainsRune(v, 0) || seen[v] {
				return invalid("duplicate or invalid enum option %q in %q", v, a.Name)
			}
			seen[v] = true
		}
	}
	if a.Type == "decimal" {
		if a.Precision < 1 || a.Precision > 38 || a.Scale < 0 || a.Scale > a.Precision {
			return invalid("invalid decimal precision or scale on attribute %q", a.Name)
		}
	}
	if a.MinLength != nil && a.MaxLength != nil && *a.MinLength > *a.MaxLength {
		return invalid("impossible length on attribute %q", a.Name)
	}
	if a.Minimum != nil && a.Maximum != nil && *a.Minimum > *a.Maximum {
		return invalid("inverted bounds on attribute %q", a.Name)
	}
	if a.Currency != "" && !regexp.MustCompile("^[A-Z]{3}$").MatchString(a.Currency) {
		return invalid("invalid currency on attribute %q", a.Name)
	}
	if a.Type == "money" && a.Currency == "" {
		return invalid("money attribute %q requires currency", a.Name)
	}
	if a.Default != nil {
		if err := checkAttributeValue(a, a.Default); err != nil {
			return invalid("invalid default for attribute %q: %v", a.Name, err)
		}
	}
	return nil
}

func attributeShape(a Attribute) string {
	b, _ := json.Marshal(struct {
		Type      string   `json:"type"`
		Nullable  bool     `json:"nullable,omitempty"`
		Format    string   `json:"format,omitempty"`
		MinLength *int     `json:"minLength,omitempty"`
		MaxLength *int     `json:"maxLength,omitempty"`
		Minimum   *int64   `json:"minimum,omitempty"`
		Maximum   *int64   `json:"maximum,omitempty"`
		Precision int      `json:"precision,omitempty"`
		Scale     int      `json:"scale,omitempty"`
		Currency  string   `json:"currency,omitempty"`
		Options   []string `json:"options,omitempty"`
	}{a.Type, a.Nullable, a.Format, a.MinLength, a.MaxLength, a.Minimum, a.Maximum, a.Precision, a.Scale, a.Currency, a.enumValues()})
	return string(b)
}

func storedName(f Field) string {
	if f.ForeignKey != "" {
		return f.ForeignKey
	}
	return f.Name
}

func snakeName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// UniqueWithIndexes returns the unique indexes declared by uniqueWith on this collection.
// Names match the upstream Entity v3 index names.
func (c Collection) UniqueWithIndexes() []domain.IndexSpec {
	fields := map[string]Field{}
	stored := map[string]string{}
	for _, f := range c.Fields {
		fields[f.Name] = f
		stored[storedName(f)] = f.Name
	}
	var out []domain.IndexSpec
	table := snakeName(c.Name)
	for _, f := range c.Fields {
		if len(f.UniqueWith) == 0 {
			continue
		}
		logical := append([]string{f.Name}, f.UniqueWith...)
		dataFields := make([]string, len(logical))
		cols := make([]string, len(logical))
		for i, name := range logical {
			fieldName := name
			if resolved, ok := stored[name]; ok {
				fieldName = resolved
			}
			fd := fields[fieldName]
			dataFields[i] = storedName(fd)
			cols[i] = snakeName(dataFields[i])
		}
		out = append(out, domain.IndexSpec{
			Name:       uniqueIndexName(table, cols),
			Collection: c.Name,
			Fields:     dataFields,
			Unique:     true,
		})
	}
	return out
}

func uniqueIndexName(table string, cols []string) string {
	payload, _ := json.Marshal([]any{table, cols, true})
	sum := sha256.Sum256(payload)
	return "entity_idx_" + hex.EncodeToString(sum[:])[:24]
}

// PrepareAttributes validates typed attributes and, on create, fills attribute defaults.
// The returned map is the input map, updated when defaults are applied.
func (m Model) PrepareAttributes(collection string, data map[string]any, patch bool) (map[string]any, error) {
	col, ok := m.CollectionByName(collection)
	if !ok {
		return data, fmt.Errorf("%w: unknown collection %q", domain.ErrNotFound, collection)
	}
	if len(col.AttributeSets) == 0 {
		return data, nil
	}
	holder := col.AttributesField
	raw, present := data[holder]
	if !present && patch {
		return data, checkMergedAttributes(col, data, true)
	}
	values, err := attributeObject(raw, present)
	if err != nil {
		return data, err
	}
	chosen, known, err := selectAttributes(col, data, patch)
	if err != nil {
		return data, err
	}
	for key, v := range values {
		a, ok := known[key]
		if !ok {
			return data, invalid("unknown attribute: %s", key)
		}
		if err := checkAttributeValue(a, v); err != nil {
			return data, err
		}
	}
	if chosen != nil && !patch {
		filled := false
		for _, a := range chosen.Attributes {
			if _, ok := values[a.Name]; ok {
				continue
			}
			if a.Default != nil || a.nullDefault {
				values[a.Name] = a.Default
				filled = true
				continue
			}
			if a.Required {
				return data, invalid("missing attribute: %s", a.Name)
			}
		}
		// Preserve an absent or null attributes object when no defaults were filled.
		if filled {
			if data == nil {
				data = map[string]any{}
			}
			data[holder] = values
		}
	}
	if patch {
		if err := checkMergedAttributes(col, data, false); err != nil {
			return data, err
		}
	}
	return data, nil
}

func checkMergedAttributes(col Collection, data map[string]any, missingHolder bool) error {
	_ = missingHolder
	return nil
}

// CheckAttributeCompleteness validates the attributes of a merged record.
func (m Model) CheckAttributeCompleteness(collection string, data map[string]any) error {
	col, ok := m.CollectionByName(collection)
	if !ok || len(col.AttributeSets) == 0 {
		return nil
	}
	values, err := attributeObject(data[col.AttributesField], data[col.AttributesField] != nil || hasKey(data, col.AttributesField))
	if err != nil {
		return err
	}
	chosen, known, err := selectAttributes(col, data, false)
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
	if chosen == nil {
		return nil
	}
	for _, a := range chosen.Attributes {
		if _, ok := values[a.Name]; !ok && a.Required && a.Default == nil {
			return invalid("missing attribute: %s", a.Name)
		}
	}
	return nil
}

func hasKey(data map[string]any, key string) bool {
	_, ok := data[key]
	return ok
}

func attributeObject(raw any, present bool) (map[string]any, error) {
	if !present || raw == nil {
		return map[string]any{}, nil
	}
	values, ok := raw.(map[string]any)
	if !ok {
		return nil, invalid("expected attribute object")
	}
	out := make(map[string]any, len(values))
	for k, v := range values {
		out[k] = v
	}
	return out, nil
}

func selectAttributes(col Collection, data map[string]any, patch bool) (*AttributeSet, map[string]Attribute, error) {
	sets := map[string]AttributeSet{}
	for _, s := range col.AttributeSets {
		sets[s.Name] = s
	}
	known := map[string]Attribute{}
	if col.AttributeSetField == "" {
		set := col.AttributeSets[0]
		for _, a := range set.Attributes {
			known[a.Name] = a
		}
		return &set, known, nil
	}
	sel, present := data[col.AttributeSetField]
	if present && sel != nil {
		name, ok := sel.(string)
		if !ok {
			return nil, nil, invalid("attribute set selector must be a string")
		}
		set, ok := sets[name]
		if !ok {
			return nil, nil, invalid("unknown attribute set: %s", name)
		}
		for _, a := range set.Attributes {
			known[a.Name] = a
		}
		return &set, known, nil
	}
	if !patch {
		return nil, nil, invalid("attribute set is required")
	}
	for _, s := range col.AttributeSets {
		for _, a := range s.Attributes {
			known[a.Name] = a
		}
	}
	return nil, known, nil
}

func checkAttributeValue(a Attribute, v any) error {
	if v == nil {
		if a.Nullable {
			return nil
		}
		return invalid("attribute %q cannot be null", a.Name)
	}
	switch a.Type {
	case "boolean":
		if _, ok := v.(bool); !ok {
			return invalid("attribute %q expects boolean", a.Name)
		}
	case "integer", "money":
		n, ok := asInt(v)
		if !ok {
			return invalid("attribute %q expects integer", a.Name)
		}
		if a.Minimum != nil && n < *a.Minimum {
			return invalid("attribute %q is below minimum", a.Name)
		}
		if a.Maximum != nil && n > *a.Maximum {
			return invalid("attribute %q is above maximum", a.Name)
		}
	case "enum":
		s, ok := v.(string)
		if !ok {
			return invalid("attribute %q expects string", a.Name)
		}
		for _, allowed := range a.enumValues() {
			if allowed == s {
				return nil
			}
		}
		return invalid("invalid enum value %q for attribute %q", s, a.Name)
	case "decimal":
		s, ok := v.(string)
		if !ok || !decimalOK(s, a.Precision, a.Scale) {
			return invalid("attribute %q expects decimal with scale %d", a.Name, a.Scale)
		}
	case "date", "datetime", "timestamp":
		s, ok := v.(string)
		if !ok || !timeOK(a.Type, s) {
			return invalid("attribute %q expects %s", a.Name, a.Type)
		}
	default:
		s, ok := v.(string)
		if !ok {
			return invalid("attribute %q expects string", a.Name)
		}
		n := utf8.RuneCountInString(s)
		if a.MinLength != nil && n < *a.MinLength {
			return invalid("attribute %q is shorter than minLength", a.Name)
		}
		if a.MaxLength != nil && n > *a.MaxLength {
			return invalid("attribute %q is longer than maxLength", a.Name)
		}
	}
	return nil
}

func asInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		if n != float64(int64(n)) {
			return 0, false
		}
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}

func decimalOK(s string, precision, scale int) bool {
	if s == "" || strings.HasPrefix(s, "-0") && (s == "-0" || strings.HasPrefix(s, "-0.")) && strings.Trim(strings.TrimPrefix(s, "-"), "0.") == "" {
		return false
	}
	body := strings.TrimPrefix(s, "-")
	whole, frac, hasFrac := strings.Cut(body, ".")
	if whole == "" || (len(whole) > 1 && whole[0] == '0') {
		return false
	}
	for _, r := range whole {
		if r < '0' || r > '9' {
			return false
		}
	}
	if scale == 0 {
		if hasFrac {
			return false
		}
	} else {
		if !hasFrac || len(frac) != scale {
			return false
		}
		for _, r := range frac {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	digits := strings.TrimLeft(whole, "0")
	return len(digits) <= precision-scale
}

func timeOK(kind, s string) bool {
	layout := "2006-01-02"
	switch kind {
	case "datetime":
		layout = "2006-01-02T15:04"
	case "timestamp":
		layout = "2006-01-02T15:04:05Z"
	}
	t, err := time.Parse(layout, s)
	return err == nil && t.Format(layout) == s
}

// ReferenceFingerprintV3 computes the upstream fastygo/entity canonical fingerprint.
// It does not replace the stored projection fingerprint.
func ReferenceFingerprintV3(raw json.RawMessage) (string, error) {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return "", invalid("invalid entity JSON: %v", err)
	}
	delete(doc, "$schema")
	cols, _ := doc["collections"].([]any)
	for _, item := range cols {
		c, _ := item.(map[string]any)
		delete(c, "title")
		for _, key := range []string{"timestamps", "versioned", "singleton", "indexes"} {
			if emptyish(c[key]) {
				delete(c, key)
			}
		}
		if indexes, ok := c["indexes"].([]any); ok {
			for _, idx := range indexes {
				im, _ := idx.(map[string]any)
				if emptyish(im["unique"]) {
					delete(im, "unique")
				}
			}
			sort.SliceStable(indexes, func(i, j int) bool {
				return fieldSeq(indexes[i]) < fieldSeq(indexes[j])
			})
		}
		for _, key := range []string{"attributeSets", "variantAxes"} {
			if emptyish(c[key]) {
				delete(c, key)
			}
		}
		if sets, ok := c["attributeSets"].([]any); ok {
			for _, set := range sets {
				sm, _ := set.(map[string]any)
				delete(sm, "title")
				attrs, _ := sm["attributes"].([]any)
				for _, attr := range attrs {
					normalizeField(attr)
				}
				sort.SliceStable(attrs, func(i, j int) bool { return nameOf(attrs[i]) < nameOf(attrs[j]) })
			}
			sort.SliceStable(sets, func(i, j int) bool { return nameOf(sets[i]) < nameOf(sets[j]) })
		}
		fields, _ := c["fields"].([]any)
		for _, f := range fields {
			fm, _ := f.(map[string]any)
			if emptyish(fm["uniqueWith"]) {
				delete(fm, "uniqueWith")
			}
			normalizeField(f)
		}
		sort.SliceStable(fields, func(i, j int) bool { return nameOf(fields[i]) < nameOf(fields[j]) })
	}
	sort.SliceStable(cols, func(i, j int) bool { return nameOf(cols[i]) < nameOf(cols[j]) })
	b, err := canonicalJSON(doc)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "3:" + hex.EncodeToString(sum[:]), nil
}

func normalizeField(v any) {
	f, _ := v.(map[string]any)
	delete(f, "title")
	if opts, ok := f["options"].([]any); ok {
		sort.SliceStable(opts, func(i, j int) bool { return valueOf(opts[i]) < valueOf(opts[j]) })
		for _, o := range opts {
			om, _ := o.(map[string]any)
			delete(om, "label")
		}
	}
	for _, key := range []string{"required", "nullable", "unique", "minLength"} {
		if emptyish(f[key]) {
			delete(f, key)
		}
	}
}

func emptyish(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case json.Number:
		return x == "0"
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

func nameOf(v any) string {
	m, _ := v.(map[string]any)
	s, _ := m["name"].(string)
	return s
}

func valueOf(v any) string {
	m, _ := v.(map[string]any)
	s, _ := m["value"].(string)
	return s
}

func fieldSeq(v any) string {
	m, _ := v.(map[string]any)
	fields, _ := m["fields"].([]any)
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i], _ = f.(string)
	}
	return strings.Join(parts, "\x00")
}

func canonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeCanonical(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonical(buf *bytes.Buffer, v any) error {
	return writeCanonicalDepth(buf, v, 0)
}

func writeCanonicalDepth(buf *bytes.Buffer, v any, depth int) error {
	switch v.(type) {
	case []any, map[string]any:
		if depth >= maxPortableDepth {
			return invalid("portable JSON nesting exceeds %d", maxPortableDepth)
		}
	}
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		enc := json.NewEncoder(buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(x); err != nil {
			return err
		}
		b := buf.Bytes()
		if len(b) > 0 && b[len(b)-1] == '\n' {
			buf.Truncate(len(b) - 1)
		}
	case json.Number:
		buf.WriteString(x.String())
	case []any:
		buf.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalDepth(buf, item, depth+1); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalDepth(buf, k, depth+1); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := writeCanonicalDepth(buf, x[k], depth+1); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("unsupported canonical value %T", v)
	}
	return nil
}
