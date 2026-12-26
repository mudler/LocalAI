package functions

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// parseJSONLegacyDecoderOnly is parseJSONLegacy before skipNonJSON: one
// decoder for every position it stops at.
func parseJSONLegacyDecoderOnly(s string) ([]map[string]any, error) {
	var objs []map[string]any
	offset := 0
	for offset < len(s) {
		var obj map[string]any
		decoder := json.NewDecoder(strings.NewReader(s[offset:]))
		err := decoder.Decode(&obj)
		switch {
		case errors.Is(err, io.EOF):
			return objs, nil
		case err == nil:
			offset += int(decoder.InputOffset())
			objs = append(objs, obj)
		default:
			var syntaxErr *json.SyntaxError
			var unmarshalTypeErr *json.UnmarshalTypeError
			switch {
			case errors.As(err, &syntaxErr):
				offset += int(syntaxErr.Offset)
			case errors.As(err, &unmarshalTypeErr):
				offset += int(unmarshalTypeErr.Offset)
			default:
				return objs, err
			}
		}
	}
	return objs, nil
}

var legacyFragments = []string{
	" ", "\n", "\t", "\r", "word", "the", "fun", "nope", "tru", "true", "fals", "false", "nul", "null", "nulls",
	"t", "f", "n", "tr", "fa", "nu", "x", "ü", "日本", "\xff", "\xc3",
	"{", "}", "[", "]", ":", ",", "\"", "\"text\"", "-", "-1", "12", "3.5e2", "0x",
	`{"name": "get_weather", "arguments": {"city": "Rome"}}`, `{"name": "f"`, `[{"name": "g", "arguments": {}}]`,
	`{"a": [1, 2, {"b": null}]}`, `{"bad": }`, `{"k": tru}`, "\\", "\\n",
}

var _ = Describe("parseJSONLegacy", func() {
	It("recovers objects immediately following broken JSON literals and syntax errors", func() {
		call := map[string]any{"name": "f", "arguments": map[string]any{}}
		cases := []struct {
			name string
			in   string
			want []map[string]any
		}{
			{name: "word not ending in literal prefix", in: `now{"name":"f","arguments":{}}`, want: []map[string]any{call}},
			{name: "word ending in n before brace", in: `json{"name":"f","arguments":{}}`, want: []map[string]any{call}},
			{name: "markdown fence without newline", in: "```json{\"name\":\"f\",\"arguments\":{}}```", want: []map[string]any{call}},
			{name: "partial true literal before brace", in: `tr{"name":"f","arguments":{}}`, want: []map[string]any{call}},
			{name: "partial false literal before brace", in: `fals{"name":"f","arguments":{}}`, want: []map[string]any{call}},
			{name: "partial null literal before brace", in: `nul{"name":"f","arguments":{}}`, want: []map[string]any{call}},
			{name: "complete true literal before brace", in: `true{"name":"f","arguments":{}}`, want: []map[string]any{call}},
			{name: "complete false literal before brace", in: `false{"name":"f","arguments":{}}`, want: []map[string]any{call}},
			{name: "minus sign before brace", in: `-{"name":"f","arguments":{}}`, want: []map[string]any{call}},
			{name: "invalid number before brace", in: `0x{"name":"f","arguments":{}}`, want: []map[string]any{call}},
			{name: "malformed object followed by valid object", in: `{"bad": }{"name":"f","arguments":{}}`, want: []map[string]any{call}},
			{name: "nested object inside array", in: `Answer [1, 2, {"b": null}] done`, want: []map[string]any{{"b": nil}}},
		}
		for _, tc := range cases {
			got, err := ParseJSON(tc.in)
			Expect(err).ToNot(HaveOccurred(), tc.name)
			Expect(got).To(Equal(tc.want), tc.name)
		}
	})

	It("handles unclosed brace after broken literal without panicking across Go versions", func() {
		got, err := parseJSONLegacy("0x\tfals{\"name\": \"f\"")
		Expect(err).To(HaveOccurred())
		Expect(got).To(BeEmpty())
	})

	It("matches legacyJSONScan across randomized fragment combinations", func() {
		r := rand.New(rand.NewSource(7))
		for run := range 20000 {
			var b strings.Builder
			for range 1 + r.Intn(12) {
				b.WriteString(legacyFragments[r.Intn(len(legacyFragments))])
			}
			s := b.String()
			want, wantErr := parseJSONLegacy(s)
			var scan legacyJSONScan
			got, gotErr := scan.scan(s)
			at := fmt.Sprintf("run %d input %q", run, s)
			Expect(got).To(Equal(want), at)
			Expect(gotErr == nil).To(Equal(wantErr == nil), at)
		}
	})
})

// BenchmarkParseJSONLegacy parses a prose answer that ends in a tool call, as
// the stream worker does for each token once the call starts.
func BenchmarkParseJSONLegacy(b *testing.B) {
	prose := strings.Repeat(" the function is not here but the answer follows, 42 times.", 40)
	s := prose + `{"name": "get_weather", "arguments": {"location": "Rome"}}`
	b.Run("decoder-only", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = parseJSONLegacyDecoderOnly(s)
		}
	})
	b.Run("skip", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = parseJSONLegacy(s)
		}
	})
}
