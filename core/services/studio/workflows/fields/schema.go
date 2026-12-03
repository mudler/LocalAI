package fields

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Property is one property of a JSON schema object read as a field.
type Property struct {
	// Field has the name, the type, the English description and, for a list,
	// the type its items declare (empty when they declare none). Nested
	// fields are not read: parse Schema or ItemsSchema for them.
	Field
	// Schema and ItemsSchema are the schemas of the property and its items.
	Schema, ItemsSchema json.RawMessage
}

// ParseSchema reads the properties of a JSON schema object, in the order the
// schema writes them, and the names it requires. It gives nothing for a
// schema it cannot read. An error with properties means that some property
// is not as expected and was read as far as possible.
func ParseSchema(raw json.RawMessage) ([]Property, []string, error) {
	var s struct {
		Properties json.RawMessage `json:"properties"`
		Required   []string        `json:"required"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, nil, err
	}
	if len(s.Properties) == 0 {
		return nil, nil, nil
	}
	var props map[string]json.RawMessage
	if err := json.Unmarshal(s.Properties, &props); err != nil {
		return nil, nil, err
	}
	var out []Property
	var errs []error
	for _, name := range keyOrder(s.Properties) {
		var p struct {
			Type        any             `json:"type"`
			Format      string          `json:"format"`
			Description string          `json:"description"`
			Items       json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(props[name], &p); err != nil {
			errs = append(errs, err)
		}
		prop := Property{Field: Field{Path: name, Type: schemaType(p.Type, p.Format)}, Schema: props[name], ItemsSchema: p.Items}
		if p.Description != "" {
			prop.Description = map[string]string{"en": p.Description}
		}
		if prop.Type == List && len(p.Items) > 0 {
			var it struct {
				Type   any    `json:"type"`
				Format string `json:"format"`
			}
			// Items that cannot be read declare no type.
			_ = json.Unmarshal(p.Items, &it)
			if it.Type != nil {
				prop.Items = schemaType(it.Type, it.Format)
			}
		}
		out = append(out, prop)
	}
	return out, s.Required, errors.Join(errs...)
}

// keyOrder gives the keys of a JSON object in the order they are written.
func keyOrder(raw json.RawMessage) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var out []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return out
		}
		k, _ := t.(string)
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return out
		}
		out = append(out, k)
	}
	return out
}

// schemaType maps a JSON schema type to a field type. A type list (such as
// ["string","null"]) takes its first type that is not null.
func schemaType(t any, format string) Type {
	name, _ := t.(string)
	if list, ok := t.([]any); ok {
		for _, x := range list {
			if s, _ := x.(string); s != "" && s != "null" {
				name = s
				break
			}
		}
	}
	switch name {
	case "number", "integer":
		return Number
	case "boolean":
		return YesNo
	case "array":
		return List
	case "object":
		return Record
	case "string":
		if format == "date-time" || format == "date" {
			return Time
		}
	}
	return Text
}
