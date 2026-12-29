// SPDX-License-Identifier: MIT
package toolargs

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// args builds an argument object of exactly n bytes with one string property.
// Bind adds `,"tool":"t"` (11 bytes) to what the add-on receives.
func args(n int) json.RawMessage {
	const frame = `{"content":""}`
	return json.RawMessage(`{"content":"` + strings.Repeat("a", n-len(frame)) + `"}`)
}

var _ = Describe("the argument limit", func() {
	It("is one MiB and one byte more is refused", func() {
		Expect(MaxArgumentBytes).To(Equal(1<<20), "limit must be 1 MiB")
		params := map[string]any{"properties": map[string]any{"content": map[string]any{"type": "string"}}}
		// The limit is on what the add-on receives: the tool key counts.
		const toolKey = len(`,"tool":"t"`)
		_, body, err := Bind("t", params, args(MaxArgumentBytes-toolKey), false)
		Expect(err).ToNot(HaveOccurred(), "a body of exactly 1 MiB must be accepted")
		Expect(body).To(HaveLen(MaxArgumentBytes))
		_, _, err = Bind("t", params, args(MaxArgumentBytes-toolKey+1), false)
		Expect(err).To(MatchError(ErrInvalid), "a body of 1 MiB + 1 byte must be refused")
		_, _, err = Bind("t", params, args(MaxArgumentBytes+1), false)
		Expect(err).To(MatchError(ErrInvalid), "an input over 1 MiB must be refused")
	})
})

var _ = Describe("the resource ID of a conversation", func() {
	It("is valid, stable and distinct for 200 random conversation IDs", func() {
		seen := map[string]string{}
		for range 200 {
			raw := make([]byte, 12)
			_, err := rand.Read(raw)
			Expect(err).ToNot(HaveOccurred())
			id := hex.EncodeToString(raw) // the shape of a chat ID: digit-first about 6 times in 10
			Expect(ValidConversationID(id)).To(BeTrue())
			got := ActionResourceID(id)
			Expect(ValidResourceID(got)).To(BeTrue(), got)
			Expect(ActionResourceID(id)).To(Equal(got))
			Expect(seen).ToNot(HaveKey(got))
			seen[got] = id
		}
		// The longest conversation ID, in mixed case, still maps.
		Expect(ValidResourceID(ActionResourceID("A" + strings.Repeat("Z._:-", 25)))).To(BeTrue())
	})
})

var _ = Describe("the refusal text", func() {
	params := map[string]any{
		"required": []any{"path"},
		"properties": map[string]any{
			"path":       map[string]any{"type": "string", "maxLength": float64(120), "minLength": float64(2)},
			"kind":       map[string]any{"type": "string", "enum": []any{"copy", "move"}},
			"count":      map[string]any{"type": "integer", "minimum": float64(1), "maximum": float64(5)},
			"tags":       map[string]any{"type": "array", "maxItems": float64(2)},
			"flag":       map[string]any{"type": "boolean"},
			"nested":     map[string]any{"type": "object"},
			"resourceId": map[string]any{"type": "string"},
		},
	}
	secret := "secret-value-" + strings.Repeat("x", 130)

	DescribeTable("names the tool, the field and the rule, and keeps ErrInvalid",
		func(raw, want string, omitResource bool) {
			_, _, err := Bind("file-attach", params, json.RawMessage(raw), omitResource)
			Expect(err).To(HaveOccurred())
			Expect(errors.Is(err, ErrInvalid)).To(BeTrue(), "the outcome class must stay invalid_arguments")
			Expect(err.Error()).To(Equal(want))
			Expect(err.Error()).ToNot(ContainSubstring("secret-value"), "no argument value may be echoed")
			Expect(err.Error()).ToNot(ContainSubstring("{"))
			Expect(err.Error()).ToNot(ContainSubstring("}"))
			Expect(err.Error()).ToNot(HavePrefix(" "))
		},
		Entry("unknown property lists the accepted ones",
			`{"path":"a.txt","id":"pay-1"}`,
			`Tool file-attach refused the arguments. Property "id" is not known. Use only these properties: count, flag, kind, nested, path, resourceId, tags. Fix the call and send it again.`, false),
		Entry("path over the limit gives length and limit",
			`{"path":"`+secret+`"}`,
			`Tool file-attach refused the arguments. Property "path" has 143 characters. The most allowed is 120. Fix the call and send it again.`, false),
		Entry("string under the minimum",
			`{"path":"a"}`,
			`Tool file-attach refused the arguments. Property "path" has 1 characters. The least allowed is 2. Fix the call and send it again.`, false),
		Entry("wrong type names the expected type",
			`{"path":["`+secret+`"]}`,
			`Tool file-attach refused the arguments. Property "path" must be a string. Fix the call and send it again.`, false),
		Entry("integer expected",
			`{"path":"a.txt","count":"`+secret+`"}`,
			`Tool file-attach refused the arguments. Property "count" must be an integer. Fix the call and send it again.`, false),
		Entry("enum lists the allowed values",
			`{"path":"a.txt","kind":"`+secret+`"}`,
			`Tool file-attach refused the arguments. Property "kind" must be one of: copy, move. Fix the call and send it again.`, false),
		Entry("number above the maximum",
			`{"path":"a.txt","count":9}`,
			`Tool file-attach refused the arguments. Property "count" is above the most allowed, 5. Fix the call and send it again.`, false),
		Entry("array too long",
			`{"path":"a.txt","tags":["`+secret+`","b","c"]}`,
			`Tool file-attach refused the arguments. Property "tags" has 3 items. The most allowed is 2. Fix the call and send it again.`, false),
		Entry("missing required field",
			`{"kind":"copy"}`,
			`Tool file-attach refused the arguments. Required property "path" is missing. Fix the call and send it again.`, false),
		Entry("bad resource id shape",
			`{"path":"a.txt","resourceId":"Bad_ID-`+secret+`"}`,
			`Tool file-attach refused the arguments. Property "resourceId" is not a valid resource id. Use lowercase letters, digits and hyphens, start with a letter, at most 64 characters. Fix the call and send it again.`, false),
		Entry("not valid JSON",
			`{"path":"`+secret,
			`Tool file-attach refused the arguments. The arguments are not one valid JSON object. Send one object, with no repeated property and no text after it. Fix the call and send it again.`, false),
		Entry("empty arguments",
			``,
			`Tool file-attach refused the arguments. The arguments are empty. Send one JSON object. Fix the call and send it again.`, false),
		Entry("only the first three problems are listed",
			`{"a":1,"b":2,"c":3,"d":4}`,
			`Tool file-attach refused the arguments. Property "a" is not known. Use only these properties: count, flag, kind, nested, path, resourceId, tags. Property "b" is not known. Use only these properties: count, flag, kind, nested, path, resourceId, tags. Property "c" is not known. Use only these properties: count, flag, kind, nested, path, resourceId, tags. More problems are not shown. Fix the call and send it again.`, false),
		Entry("braces in an unknown name are replaced",
			`{"x{y}":1,"path":"a.txt"}`,
			`Tool file-attach refused the arguments. Property "x?y?" is not known. Use only these properties: count, flag, kind, nested, path, resourceId, tags. Fix the call and send it again.`, false),
	)

	It("refuses arguments over the size cap with the size and the limit", func() {
		big := args(MaxArgumentBytes + 1)
		_, _, err := Bind("file-attach", params, big, false)
		Expect(errors.Is(err, ErrInvalid)).To(BeTrue())
		Expect(err.Error()).To(Equal("Tool file-attach refused the arguments. The arguments are 1048577 bytes. The most allowed is 1048576 bytes. Send less data. Fix the call and send it again."))
	})

	It("says a tool without properties takes none", func() {
		_, _, err := Bind("t", map[string]any{}, json.RawMessage(`{"id":"x"}`), false)
		Expect(errors.Is(err, ErrInvalid)).To(BeTrue())
		Expect(err.Error()).To(Equal(`Tool t refused the arguments. Property "id" is not known. This tool takes no properties. Fix the call and send it again.`))
	})

	It("cuts a long unknown name", func() {
		_, _, err := Bind("t", map[string]any{}, json.RawMessage(`{"`+strings.Repeat("k", 100)+`":1}`), false)
		Expect(err.Error()).To(ContainSubstring(strings.Repeat("k", 40) + `..."`))
		Expect(err.Error()).ToNot(ContainSubstring(strings.Repeat("k", 41)))
	})

	It("still accepts a good call", func() {
		res, body, err := Bind("file-attach", params, json.RawMessage(`{"path":"a.txt","resourceId":"r-1"}`), false)
		Expect(err).ToNot(HaveOccurred())
		Expect(res).To(Equal("r-1"))
		Expect(string(body)).To(ContainSubstring(`"tool":"file-attach"`))
	})

	It("keeps the reserved-field refusal separate", func() {
		_, _, err := Bind("t", params, json.RawMessage(`{"role":"admin"}`), false)
		Expect(errors.Is(err, ErrForbiddenArgument)).To(BeTrue())
	})
})
