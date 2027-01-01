// SPDX-License-Identifier: MIT

package script

import (
	"encoding/json"
	"fmt"
	"math"
	"unicode/utf8"
)

// validateArgs checks the arguments against the top level of the tool schema:
// required and unknown properties, the type of each property, string length,
// numeric range and enum. The host validates the same schema before the call,
// so this is the second line, for a call that reaches the add-on by another way.
func validateArgs(schema map[string]any, args map[string]any) error {
	props, _ := schema["properties"].(map[string]any)
	if req, ok := schema["required"].([]any); ok {
		for _, r := range req {
			if name, _ := r.(string); name != "" {
				if _, ok := args[name]; !ok {
					return fmt.Errorf("missing argument %q", name)
				}
			}
		}
	}
	for k, v := range args {
		ps, ok := props[k].(map[string]any)
		if !ok {
			return fmt.Errorf("unknown argument %q", k)
		}
		if err := validateValue(k, ps, v); err != nil {
			return err
		}
	}
	return nil
}

func validateValue(name string, s map[string]any, v any) error {
	bad := func(what string) error { return fmt.Errorf("argument %q %s", name, what) }
	if t, ok := s["type"].(string); ok {
		okType := false
		switch t {
		case "string":
			_, okType = v.(string)
		case "boolean":
			_, okType = v.(bool)
		case "number":
			_, okType = v.(float64)
		case "integer":
			f, isNum := v.(float64)
			okType = isNum && f == math.Trunc(f)
		case "array":
			_, okType = v.([]any)
		case "object":
			_, okType = v.(map[string]any)
		default:
			okType = true
		}
		if !okType {
			return bad("must be " + t)
		}
	}
	if str, ok := v.(string); ok {
		if n, ok := s["maxLength"].(float64); ok && float64(utf8.RuneCountInString(str)) > n {
			return bad("is too long")
		}
		if n, ok := s["minLength"].(float64); ok && float64(utf8.RuneCountInString(str)) < n {
			return bad("is too short")
		}
	}
	if f, ok := v.(float64); ok {
		if n, ok := s["minimum"].(float64); ok && f < n {
			return bad("is below the minimum")
		}
		if n, ok := s["maximum"].(float64); ok && f > n {
			return bad("is above the maximum")
		}
	}
	if en, ok := s["enum"].([]any); ok {
		found := false
		for _, e := range en {
			if a, _ := json.Marshal(e); string(a) == mustJSON(v) {
				found = true
			}
		}
		if !found {
			return bad("is not one of the allowed values")
		}
	}
	return nil
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
