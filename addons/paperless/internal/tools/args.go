// SPDX-License-Identifier: MIT
package tools

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// bad is a refusal of the request with a short, fixed reason. The reason
// reaches the model, so it never holds text from the server or the token.
func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", protocol.ErrBadRequest, fmt.Sprintf(format, a...))
}

// decodeArgs reads the arguments of a tool, less the tool name and the
// server, into v. An unknown field or a value of the wrong type is a refusal.
func decodeArgs(raw map[string]json.RawMessage, v any) error {
	b, _ := json.Marshal(raw)
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return bad("the arguments do not match the tool")
	}
	return nil
}

// checkQuery accepts the text of a search: one line of MinQuery to MaxQuery
// characters. The reasons are short so the model can correct the call.
func checkQuery(s string) (string, error) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	switch {
	case !utf8.ValidString(s):
		return "", bad("query is not valid text")
	case n == 0:
		return "", bad("query is required: give %d to %d characters of words to look for", MinQuery, MaxQuery)
	case n < MinQuery:
		return "", bad("query is too short: give at least %d characters", MinQuery)
	case n > MaxQuery:
		return "", bad("query is too long: give at most %d characters", MaxQuery)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", bad("query is one line of text, with no control characters")
		}
	}
	return s, nil
}

// checkName accepts an optional filter text of at most max characters.
func checkName(what, s string, max int) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max || !utf8.ValidString(s) {
		return "", bad("%s has at most %d characters", what, max)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", bad("%s has a control character", what)
		}
	}
	return s, nil
}

// maxID bounds a number that names a Paperless object.
const maxID = 1 << 31

// checkID accepts the number of a document, a tag, a type or a
// correspondent from an earlier result.
func checkID(what string, id *int, required bool) error {
	if id == nil {
		if required {
			return bad("%s is required: the number of the document from an earlier result", what)
		}
		return nil
	}
	if *id < 1 || *id >= maxID {
		return bad("%s is a number from an earlier result", what)
	}
	return nil
}

// clean makes text from the server safe to show on plain lines: control
// characters other than newlines and tabs become spaces.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, s)
}

// oneLine is text for a name or a title: a single line of at most n
// characters, cut with "..." when it is longer.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(clean(s)), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n])) + "..."
}

var tagShape = regexp.MustCompile(`<[^>]*>`)

// excerpt is the highlight of a search hit as plain text. Paperless marks the
// match with HTML; the markup is dropped, never passed on.
func excerpt(s string) string {
	return oneLine(html.UnescapeString(tagShape.ReplaceAllString(s, "")), MatchLength)
}

// pageSize is the size of a page: def when not given, never above max.
func pageSize(n, def, max int) int {
	if n < 1 {
		return def
	}
	return min(n, max)
}
