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
		if rawID, ok := c["idStrategy"]; ok {
			_ = json.Unmarshal(rawID, &m.Collections[i].IDStrategy)
		}
		if rawTS, ok := c["timestamps"]; ok {
			_ = json.Unmarshal(rawTS, &m.Collections[i].Timestamps)
		}
		if rawVer, ok := c["versioned"]; ok {
			_ = json.Unmarshal(rawVer, &m.Collections[i].Versioned)
		}
		if rawSing, ok := c["singleton"]; ok {
			_ = json.Unmarshal(rawSing, &m.Collections[i].Singleton)
		}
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
				fd := &m.Collections[i].Fields[j]
				if v, ok := f["unique"]; ok {
					_ = json.Unmarshal(v, &fd.Unique)
				}
				if v, ok := f["foreignKey"]; ok {
					_ = json.Unmarshal(v, &fd.ForeignKey)
				}
				if v, ok := f["nullable"]; ok {
					_ = json.Unmarshal(v, &fd.Nullable)
				}
				if v, ok := f["default"]; ok {
					val, err := ParsePortableJSON(v)
					if err != nil {
						return invalid("invalid default for field %q: %v", fname, err)
					}
					fd.HasDefault = true
					fd.Default = val
				}
				if v, ok := f["format"]; ok {
					_ = json.Unmarshal(v, &fd.Format)
				}
				if v, ok := f["minLength"]; ok {
					var n int
					if json.Unmarshal(v, &n) == nil {
						fd.MinLength = &n
					}
				}
				if v, ok := f["maxLength"]; ok {
					var n int
					if json.Unmarshal(v, &n) == nil {
						fd.MaxLength = &n
					}
				}
				if v, ok := f["minimum"]; ok {
					var n int64
					if json.Unmarshal(v, &n) == nil {
						fd.Minimum = &n
					}
				}
				if v, ok := f["maximum"]; ok {
					var n int64
					if json.Unmarshal(v, &n) == nil {
						fd.Maximum = &n
					}
				}
				if v, ok := f["precision"]; ok {
					_ = json.Unmarshal(v, &fd.Precision)
				}
				if v, ok := f["scale"]; ok {
					_ = json.Unmarshal(v, &fd.Scale)
				}
				if v, ok := f["currency"]; ok {
					_ = json.Unmarshal(v, &fd.Currency)
				}
				if v, ok := f["currencyField"]; ok {
					_ = json.Unmarshal(v, &fd.CurrencyField)
				}
				if v, ok := f["schema"]; ok {
					val, err := ParsePortableJSON(v)
					if err != nil {
						return invalid("invalid schema for field %q: %v", fname, err)
					}
					if sm, ok := val.(map[string]any); ok {
						fd.Schema = sm
					}
				}
				if v, ok := f["target"]; ok {
					_ = json.Unmarshal(v, &fd.Target)
				}
				if v, ok := f["onDelete"]; ok {
					_ = json.Unmarshal(v, &fd.OnDelete)
				}
				if v, ok := f["through"]; ok {
					_ = json.Unmarshal(v, &fd.Through)
				}
			}
		}
		if err := rejectUnknownAttributeKeys(c, &m.Collections[i]); err != nil {
			return err
		}
	}
	return nil
}

func rejectUnknownAttributeKeys(c map[string]json.RawMessage, col *Collection) error {
	raw, ok := c["attributeSets"]
	if !ok {
		return nil
	}
	var sets []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sets); err != nil {
		return invalid("invalid attributeSets")
	}
	for si, set := range sets {
		for k := range set {
			if k != "name" && k != "title" && k != "attributes" {
				return invalid("unknown attribute set property %q", k)
			}
		}
		var attrs []map[string]json.RawMessage
		if err := json.Unmarshal(set["attributes"], &attrs); err != nil {
			return invalid("invalid attributes")
		}
		for ai, a := range attrs {
			for k := range a {
				switch k {
				case "name", "title", "type", "required", "nullable", "default", "format", "minLength", "maxLength", "minimum", "maximum", "precision", "scale", "currency", "options":
				default:
					return invalid("unknown attribute property %q", k)
				}
			}
			if rawDef, hasDef := a["default"]; hasDef && si < len(col.AttributeSets) && ai < len(col.AttributeSets[si].Attributes) {
				val, err := ParsePortableJSON(rawDef)
				if err != nil {
					return invalid("invalid attribute default: %v", err)
				}
				col.AttributeSets[si].Attributes[ai].Default = val
				if val == nil {
					col.AttributeSets[si].Attributes[ai].nullDefault = true
				}
			}
		}
	}
	return nil
}
