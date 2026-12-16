// Package template is the placeholder syntax of the texts of a step: a
// {name} stands for the input of that name.
package template

import (
	"encoding/json"
	"regexp"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
)

var placeholder = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// ellipsis ends a text that Cut shortened.
const ellipsis = "…"

// Inputs gives one text input for each placeholder of the texts, in the
// order of their first use. It is nil when there is none.
func Inputs(texts ...string) []fields.Field {
	var out []fields.Field
	seen := map[string]bool{}
	for _, text := range texts {
		for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				out = append(out, fields.Field{Path: m[1], Type: fields.Text})
			}
		}
	}
	return out
}

// Replace puts what with gives for its name in place of each placeholder.
func Replace(text string, with func(name string) string) string {
	return placeholder.ReplaceAllStringFunc(text, func(m string) string {
		return with(m[1 : len(m)-1])
	})
}

// Fill puts the values in place of the placeholders. A value that is
// missing or nil gives nothing.
func Fill(text string, values map[string]any) string {
	return Replace(text, func(name string) string {
		if v := values[name]; v != nil {
			return Text(v)
		}
		return ""
	})
}

// Text writes a value: a text, number or yes/no value as it is, and a list
// or a record as compact JSON.
func Text(v any) string {
	if s, ok := fields.ScalarText(v); ok {
		return s
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}

// Cut shortens s to n runes, the last of them an ellipsis.
func Cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + ellipsis
}
