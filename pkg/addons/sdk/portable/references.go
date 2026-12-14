// SPDX-License-Identifier: MIT
// Package portable validates and remaps references embedded in add-on files.
package portable

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// RewriteReferences applies a validation or mapping hook to a JSON selector.
// A wildcard walks arrays or maps. @keys visits map keys. Unknown fields and
// large integer values survive a rewrite. A nil hook clears a selected
// value such as a transient queue that belongs only to the source.
func RewriteReferences(raw []byte, selector string, visit func(string) (string, error)) ([]byte, error) {
	var root any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	invalid := errors.New("invalid portable JSON reference")
	if !json.Valid(raw) || dec.Decode(&root) != nil || len(selector) > 256 {
		return nil, invalid
	}
	var walk func(any, []string) (any, error)
	walk = func(v any, p []string) (any, error) {
		if v == nil {
			return nil, nil
		}
		if len(p) == 0 {
			if visit == nil {
				return nil, nil
			}
			id, ok := v.(string)
			if !ok {
				return nil, invalid
			}
			if id == "" {
				return id, nil
			}
			return visit(id)
		}
		switch x := v.(type) {
		case []any:
			if p[0] != "*" {
				return nil, invalid
			}
			for i, s := range x {
				a, e := walk(s, p[1:])
				if e != nil {
					return nil, e
				}
				x[i] = a
			}
		case map[string]any:
			out := make(map[string]any, len(x))
			for k, s := range x {
				var err error
				if p[0] == "@keys" && len(p) == 1 {
					if visit == nil {
						return nil, invalid
					}
					k, err = visit(k)
				} else if p[0] == "*" || p[0] == k {
					s, err = walk(s, p[1:])
				}
				if err != nil {
					return nil, err
				}
				if _, exists := out[k]; exists {
					return nil, invalid
				}
				out[k] = s
			}
			return out, nil
		default:
			return nil, invalid
		}
		return v, nil
	}
	v, err := walk(root, strings.Split(selector, "."))
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}
