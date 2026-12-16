// SPDX-License-Identifier: MIT
package studio

import (
	"encoding/json"
	"errors"
	"fmt"
)

var errToolArguments = errors.New("the arguments of this call are not one JSON object, so it was not run")

// readToolArguments reads the arguments of a tool of the LocalAI server as that
// server does, and returns the object with its text. A guard decides on the
// object and hands the tool that text, so both read the same call. Arguments
// that are not one JSON object are refused; no argument is an empty object.
func readToolArguments(args json.RawMessage) (map[string]any, json.RawMessage, error) {
	var obj map[string]any
	if len(args) > 0 {
		if err := json.Unmarshal(args, &obj); err != nil {
			return nil, nil, fmt.Errorf("%w: %v", errToolArguments, err)
		}
	}
	if obj == nil {
		obj = map[string]any{}
	}
	text, err := json.Marshal(obj)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", errToolArguments, err)
	}
	return obj, text, nil
}
