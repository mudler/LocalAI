package functions_test

import (
	"bytes"
	"log/slog"
	"strings"

	. "github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/xlog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("LogDroppedFuncCall", func() {
	const secret = "TOPSECRETVALUE"
	writeFile := Function{
		Name: "write_file",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    map[string]any{"type": "string"},
				"content": map[string]any{"type": "string"},
			},
			"required": []any{"path", "content"},
		},
	}
	declared := Functions{writeFile}

	// drop runs one call through SplitFuncCallsFor and returns the log line.
	// The tool is declared, so the call is returned to the client and logged.
	drop := func(args string, dc DropContext) string {
		var buf bytes.Buffer
		xlog.SetLogger(xlog.NewLoggerWithHandler(slog.NewTextHandler(&buf, nil), xlog.LogLevel("info")))
		forward, dropped := SplitFuncCallsFor(dc, []FuncCallResults{{Name: "write_file", Arguments: args}}, declared, "", nil)
		Expect(dropped).To(BeEmpty())
		Expect(forward).To(HaveLen(1))
		return buf.String()
	}

	DescribeTable("says why the arguments were refused, without quoting them",
		func(args string, want []string) {
			line := drop(args, DropContext{Model: "m1", Source: DropSourceAutoparser, Ended: DropEndedMaxTokens})
			Expect(strings.Count(strings.TrimSpace(line), "\n")).To(Equal(0), "one line")
			Expect(line).To(ContainSubstring("level=WARN"))
			Expect(line).To(ContainSubstring("returning a tool call whose arguments do not fit the request's tools"))
			Expect(line).To(ContainSubstring("model=m1"))
			Expect(line).To(ContainSubstring("source=autoparser"))
			Expect(line).To(ContainSubstring("ended=max_tokens"))
			for _, w := range want {
				Expect(line).To(ContainSubstring(w))
			}
			Expect(line).NotTo(ContainSubstring(secret))
		},
		Entry("truncated JSON",
			`{"path":"a.txt","content":"`+secret,
			[]string{"arguments_kind=invalid", "unexpected end of JSON input", "arguments_first_byte=brace"}),
		Entry("a JSON string",
			`"`+secret+`"`,
			[]string{"arguments_kind=string", "arguments_bytes=16"}),
		Entry("an array",
			`["`+secret+`"]`,
			[]string{"arguments_kind=array"}),
		Entry("XML-ish text",
			`<parameter=content>`+secret+`</parameter>`,
			[]string{"arguments_kind=invalid", "arguments_first_byte=angle", "invalid character looking for beginning of value", "at byte 1 of"}),
		Entry("an unquoted value",
			`{"path": `+secret+`}`,
			[]string{"arguments_kind=invalid", "invalid character looking for beginning of value (at byte 10 of", "arguments_first_byte=brace"}),
		Entry("unknown and missing names",
			`{"path":"a.txt","body":"`+secret+`"}`,
			[]string{"arguments_kind=object", "unknown_arguments=body", "missing_arguments=content"}),
	)

	It("reports an empty string of arguments", func() {
		// An empty argument string is a valid empty object for the schema
		// check, so it is dropped only for the missing required names.
		line := drop("  ", DropContext{})
		Expect(line).To(ContainSubstring("arguments_kind=empty"))
		Expect(line).To(ContainSubstring("arguments_bytes=2"))
		Expect(line).To(ContainSubstring("missing_arguments=content,path"))
		Expect(line).NotTo(ContainSubstring("model="))
		Expect(line).NotTo(ContainSubstring("ended="))
	})

	It("bounds the number and the length of the names it lists", func() {
		args := `{"` + strings.Repeat("k", 100) + `":1}`
		line := drop(args, DropContext{})
		Expect(line).To(ContainSubstring("unknown_arguments=" + strings.Repeat("k", 64) + "... "))
	})
})

var _ = Describe("DropEnded", func() {
	limit := 100
	DescribeTable("derives how generation ended",
		func(completion int, max *int, want string) { Expect(DropEnded(completion, max)).To(Equal(want)) },
		Entry("unknown count", 0, &limit, ""),
		Entry("at the limit", 100, &limit, DropEndedMaxTokens),
		Entry("below the limit", 40, &limit, DropEndedStopOrCancel),
		Entry("no limit", 500, nil, DropEndedStopOrCancel),
	)
})
