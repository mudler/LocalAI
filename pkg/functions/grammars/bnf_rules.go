package grammars

import (
	"encoding/json"
	"regexp"
)

var (
	PRIMITIVE_RULES = map[string]string{
		"boolean": `("true" | "false") space`,
		"number":  `("-"? ([0-9] | [1-9] [0-9]*)) ("." [0-9]+)? ([eE] [-+]? [0-9]+)? space`,
		"integer": `("-"? ([0-9] | [1-9] [0-9]*)) space`,
		"char": `[^"\\\x7F\x00-\x1F] |
			"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])`,
		"string": `"\"" (
			[^"\\\x7F\x00-\x1F] |
			"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
		  )* "\"" space`,
		// TODO: we shouldn't forbid \" and \\ or all unicode and have this branch here,
		// however, if we don't have it, the grammar will be ambiguous and
		// empirically results are way worse.
		"freestring": `(
			[^\x00] |
			"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
		  )* space`,
		"null": `"null" space`,
	}

	INVALID_RULE_CHARS_RE = regexp.MustCompile(`[^a-zA-Z0-9-]+`)
	// A literal holds the JSON encoding of a value, whose backslashes (\" \\
	// \n \uXXXX) must reach the output as written. GBNF reads a backslash in
	// a literal as the start of its own escape, so it must be escaped too:
	// otherwise \" ends the literal and \n, \t, \u0001 turn into raw control
	// characters, which is not valid JSON.
	GRAMMAR_LITERAL_ESCAPE_RE = regexp.MustCompile(`[\r\n"\\]`)
	GRAMMAR_LITERAL_ESCAPES   = map[string]string{
		"\r": `\r`,
		"\n": `\n`,
		`"`:  `\"`,
		`\`:  `\\`,
	}
)

const (
	SPACE_RULE = `" "?`

	arrayNewLines = `arr  ::=
  "[\n"  (
		realvalue
    (",\n"  realvalue)*
  )? "]"`

	array = `arr  ::=
  "["  (
		realvalue
    (","  realvalue)*
  )? "]"`
)

func jsonString(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
