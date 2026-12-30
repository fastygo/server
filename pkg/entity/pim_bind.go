package entity

import "encoding/json"

func markAttributeBindings(raw json.RawMessage, m *Model) error {
	var doc struct {
		Collections []map[string]json.RawMessage `json:"collections"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return invalid("invalid entity JSON: %v", err)
	}
	byName := map[string]int{}
	for i, c := range m.Collections {
		byName[c.Name] = i
	}
	for _, c := range doc.Collections {
		var name string
		if err := json.Unmarshal(c["name"], &name); err != nil {
			continue
		}
		i, ok := byName[name]
		if !ok {
			continue
		}
		_, a := c["attributeSetField"]
		_, b := c["attributesField"]
		m.Collections[i].attributeBinding = a || b
		if rawIdx, ok := c["indexes"]; ok {
			_ = json.Unmarshal(rawIdx, &m.Collections[i].Indexes)
		}
		var fields []map[string]json.RawMessage
		if err := json.Unmarshal(c["fields"], &fields); err == nil {
			byField := map[string]int{}
			for j, f := range m.Collections[i].Fields {
				byField[f.Name] = j
			}
			for _, f := range fields {
				var fname string
				if json.Unmarshal(f["name"], &fname) != nil {
					continue
				}
				j, ok := byField[fname]
				if !ok {
					continue
				}
				if rawUnique, ok := f["unique"]; ok {
					_ = json.Unmarshal(rawUnique, &m.Collections[i].Fields[j].Unique)
				}
				if rawFK, ok := f["foreignKey"]; ok {
					_ = json.Unmarshal(rawFK, &m.Collections[i].Fields[j].ForeignKey)
				}
			}
		}
		if err := rejectUnknownAttributeKeys(c); err != nil {
			return err
		}
	}
	return nil
}

func rejectUnknownAttributeKeys(c map[string]json.RawMessage) error {
	raw, ok := c["attributeSets"]
	if !ok {
		return nil
	}
	var sets []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sets); err != nil {
		return invalid("invalid attributeSets")
	}
	for _, set := range sets {
		for k := range set {
			if k != "name" && k != "title" && k != "attributes" {
				return invalid("unknown attribute set property %q", k)
			}
		}
		var attrs []map[string]json.RawMessage
		if err := json.Unmarshal(set["attributes"], &attrs); err != nil {
			return invalid("invalid attributes")
		}
		for _, a := range attrs {
			for k := range a {
				switch k {
				case "name", "title", "type", "required", "nullable", "default", "format", "minLength", "maxLength", "minimum", "maximum", "precision", "scale", "currency", "options":
				default:
					return invalid("unknown attribute property %q", k)
				}
			}
		}
	}
	return nil
}
