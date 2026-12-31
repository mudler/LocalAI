package functions

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/mudler/xlog"
)

// ToolCallMismatch explains why a parsed tool call does not fit the tools the
// request declared.
type ToolCallMismatch struct {
	Name    string
	Unknown []string // argument names the schema does not list
	Missing []string // required argument names the call left out
	Reason  string   // set when the call is refused as a whole
}

func (m ToolCallMismatch) Error() string {
	parts := []string{}
	if m.Reason != "" {
		parts = append(parts, m.Reason)
	}
	if len(m.Unknown) > 0 {
		parts = append(parts, "unknown arguments "+strings.Join(m.Unknown, ", "))
	}
	if len(m.Missing) > 0 {
		parts = append(parts, "missing required arguments "+strings.Join(m.Missing, ", "))
	}
	return fmt.Sprintf("tool call %q: %s", m.Name, strings.Join(parts, "; "))
}

// DeclaredFunctions returns the functions a request declared, from both its
// legacy functions list and its tools, first declaration of a name winning.
func DeclaredFunctions(fns Functions, tools Tools) Functions {
	seen := map[string]bool{}
	out := Functions{}
	add := func(f Function) {
		if f.Name == "" || seen[f.Name] {
			return
		}
		seen[f.Name] = true
		out = append(out, f)
	}
	for _, f := range fns {
		add(f)
	}
	for _, t := range tools {
		add(t.Function)
	}
	return out
}

// ValidateFuncCall checks a tool call against the
// declared functions: the function must exist, its arguments must be a JSON
// object, every required argument must be present, and no argument may fall
// outside the schema's properties unless the schema allows extra ones.
//
// "Allows extra ones" follows llama.cpp's grammar builder
// (common/json-schema-to-grammar.cpp): an object schema with properties is
// closed unless additionalProperties is true or a schema, so an absent
// additionalProperties is closed too. A call the grammar could not have
// produced is refused here. Argument values are not type-checked.
func ValidateFuncCall(call FuncCallResults, declared Functions) error {
	var fn *Function
	for i := range declared {
		if declared[i].Name == call.Name {
			fn = &declared[i]
			break
		}
	}
	if fn == nil {
		return ToolCallMismatch{Name: call.Name, Reason: "no such tool in the request"}
	}

	args := map[string]any{}
	if s := strings.TrimSpace(call.Arguments); s != "" {
		if err := json.Unmarshal([]byte(s), &args); err != nil {
			return ToolCallMismatch{Name: call.Name, Reason: "arguments are not a JSON object"}
		}
	}

	props, hasProps := fn.Parameters["properties"].(map[string]any)
	m := ToolCallMismatch{Name: call.Name}
	if hasProps && !allowsExtraProperties(fn.Parameters["additionalProperties"]) {
		for k := range args {
			if _, ok := props[k]; !ok {
				m.Unknown = append(m.Unknown, k)
			}
		}
	}
	for _, r := range requiredNames(fn.Parameters["required"]) {
		if _, ok := args[r]; !ok {
			m.Missing = append(m.Missing, r)
		}
	}
	if len(m.Unknown) == 0 && len(m.Missing) == 0 {
		return nil
	}
	sort.Strings(m.Unknown)
	sort.Strings(m.Missing)
	return m
}

// ValidatesToolCalls reports whether the tool calls of a response must be
// checked against declared. That is every call, from llama.cpp's autoparser
// (ChatDeltas) or from LocalAI's Go-side text parsing, unless LocalAI sent
// its own grammar (grammar is the model config's, empty when none), since
// neither path guarantees the arguments fit the schema:
//
//   - The autoparser checks the tool name against the declared tools, but
//     parses the arguments as any JSON (llama.cpp common/chat-peg-parser.cpp,
//     tool_args(schema(json(), ...)); a schema node parses only its child,
//     common/peg-parser.cpp). The schema is enforced only by the grammar built
//     from it, and under tool_choice auto that grammar exists only when the
//     template's tool format has a trigger marker
//     (common/chat-auto-parser-generator.cpp).
//   - Go-side parsing reads the model's text with no grammar at all.
//
// When a grammar did constrain the output, checking again is harmless.
// Validation is also skipped when it is turned off or the request declared
// no tools to check against.
//
// A call that fails the check is not rewritten: a call to a declared tool is
// still returned to the client (see SplitFuncCalls), a call to an
// undeclared tool is dropped.
func ValidatesToolCalls(grammar string, cfg FunctionsConfig, declared Functions) bool {
	return grammar == "" && !cfg.DisableToolCallValidation && len(declared) > 0
}

// SplitFuncCalls sorts the calls of a response into the ones to return to
// the client and the ones to drop, logging why for every call that does not
// fit the declared functions.
//
// A call to a declared tool is always returned, even when its arguments do
// not fit the schema (not a JSON object, an unknown or a missing argument):
// the client runs the tool, refuses the call and hands the error back to the
// model, which can then try again. The reason is logged. A call to a tool
// the request did not declare cannot be run by any client; it is dropped
// and logged (see UnavailableToolText for the reply that takes its place).
//
// Calls named noAction (the "just answer" sentinel) are never checked: they
// are never sent as tool calls. Calls for which serverSide (may be nil)
// reports true are never checked either: LocalAI runs those tools itself
// (MCP and add-on tools), and the executor does the same refusal.
func SplitFuncCalls(calls []FuncCallResults, declared Functions, noAction string, serverSide func(name string) bool) (forward, dropped []FuncCallResults) {
	return SplitFuncCallsFor(DropContext{}, calls, declared, noAction, serverSide)
}

// SplitFuncCallsFor is SplitFuncCalls with the facts about the response that
// the log line carries (see DropContext).
func SplitFuncCallsFor(dc DropContext, calls []FuncCallResults, declared Functions, noAction string, serverSide func(name string) bool) (forward, dropped []FuncCallResults) {
	forward = make([]FuncCallResults, 0, len(calls))
	for _, c := range calls {
		if noAction != "" && c.Name == noAction {
			forward = append(forward, c)
			continue
		}
		if serverSide != nil && serverSide(c.Name) {
			forward = append(forward, c)
			continue
		}
		if dc.Source == DropSourceText {
			// Text models write every value as text; fit them to the schema.
			c = CoerceArguments(c, declared)
		}
		err := ValidateFuncCall(c, declared)
		if err == nil {
			forward = append(forward, c)
			continue
		}
		if !declaredName(c.Name, declared) {
			LogDroppedFuncCall(c, err, dc)
			dropped = append(dropped, c)
			continue
		}
		LogForwardedFuncCall(c, err, dc)
		forward = append(forward, c)
	}
	return forward, dropped
}

func declaredName(name string, declared Functions) bool {
	for _, f := range declared {
		if f.Name == name {
			return true
		}
	}
	return false
}

// UnavailableToolText is the reply for a response whose only tool calls were
// dropped because they named tools the request did not declare, and which
// holds no other text: one plain sentence naming the tools.
func UnavailableToolText(dropped []FuncCallResults) string {
	seen := map[string]bool{}
	names := make([]string, 0, len(dropped))
	for _, c := range dropped {
		n := c.Name
		if len(n) > maxLoggedNameLen {
			n = n[:maxLoggedNameLen] + "..."
		}
		if n == "" {
			n = "(unnamed)"
		}
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return ""
	}
	if len(names) == 1 {
		return fmt.Sprintf("I tried to use a tool that is not available (%s). Please try again.", names[0])
	}
	return fmt.Sprintf("I tried to use tools that are not available (%s). Please try again.", strings.Join(names, ", "))
}

// Where a dropped tool call came from, for DropContext.Source.
const (
	DropSourceAutoparser = "autoparser" // llama.cpp's parser (ChatDeltas)
	DropSourceText       = "text"       // Go-side parsing of the model's text
)

// How generation ended, for DropContext.Ended. A cancel and a natural stop
// cannot be told apart from the token count, so they share one value.
const (
	DropEndedMaxTokens    = "max_tokens"
	DropEndedStopOrCancel = "stop_or_cancel"
)

// DropContext holds what the call site knows about the response a dropped
// tool call came from. Every field is optional and the log line leaves out
// the empty ones.
type DropContext struct {
	Model  string // the model name
	Source string // DropSourceAutoparser or DropSourceText
	Ended  string // DropEndedMaxTokens or DropEndedStopOrCancel
}

// DropEnded tells how generation ended from the completion token count and
// the max_tokens setting (nil or <= 0 means no limit): DropEndedMaxTokens when
// the count reached the limit, DropEndedStopOrCancel when it did not, and ""
// when the count is unknown.
func DropEnded(completion int, maxTokens *int) string {
	switch {
	case completion <= 0:
		return ""
	case maxTokens != nil && *maxTokens > 0 && completion >= *maxTokens:
		return DropEndedMaxTokens
	default:
		return DropEndedStopOrCancel
	}
}

// maxLoggedNames bounds the argument names a drop log line lists, and
// maxLoggedNameLen the length of each. The names are what the model wrote.
const (
	maxLoggedNames   = 10
	maxLoggedNameLen = 64
)

var invalidCharRe = regexp.MustCompile(`^invalid character .+? (looking for .*|after .*|in .*)$`)

// argumentsFacts describes tool call arguments without quoting them: the byte
// length, the top-level JSON kind ("empty", "object", "string", "array",
// "number", "bool", "null", or "invalid" when they do not parse), and for
// invalid ones the parse error with its byte offset and the class of the
// first byte. The decoder's own message quotes the offending character, so it
// is rewritten without it.
func argumentsFacts(arguments string) (length int, kind, parseErr, first string) {
	length = len(arguments)
	s := strings.TrimSpace(arguments)
	if s == "" {
		return length, "empty", "", ""
	}
	var v any
	err := json.Unmarshal([]byte(s), &v)
	if err == nil {
		switch v.(type) {
		case map[string]any:
			kind = "object"
		case []any:
			kind = "array"
		case string:
			kind = "string"
		case float64:
			kind = "number"
		case bool:
			kind = "bool"
		default:
			kind = "null"
		}
		return length, kind, "", ""
	}
	kind = "invalid"
	switch c := s[0]; {
	case c == '{':
		first = "brace"
	case c == '[':
		first = "bracket"
	case c == '"':
		first = "quote"
	case c == '<':
		first = "angle"
	case c >= '0' && c <= '9' || c == '-':
		first = "digit"
	case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
		first = "letter"
	default:
		first = "other"
	}
	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		msg := syn.Error()
		if m := invalidCharRe.FindStringSubmatch(msg); m != nil {
			msg = "invalid character " + m[1]
		}
		return length, kind, fmt.Sprintf("%s (at byte %d of %d)", msg, syn.Offset, len(s)), first
	}
	return length, kind, "not a JSON document", first
}

func boundedNames(names []string) string {
	if len(names) == 0 {
		return ""
	}
	out := make([]string, 0, maxLoggedNames+1)
	for i, n := range names {
		if i == maxLoggedNames {
			out = append(out, fmt.Sprintf("(+%d more)", len(names)-i))
			break
		}
		if len(n) > maxLoggedNameLen {
			n = n[:maxLoggedNameLen] + "..."
		}
		out = append(out, n)
	}
	return strings.Join(out, ",")
}

// droppedCallAttrs builds the key-value pairs of the drop log line. It holds
// facts about the call and never an argument value, since arguments can hold
// the contents of the user's files.
func droppedCallAttrs(call FuncCallResults, err error, dc DropContext) []any {
	attrs := []any{"error", err}
	if dc.Model != "" {
		attrs = append(attrs, "model", dc.Model)
	}
	if dc.Source != "" {
		attrs = append(attrs, "source", dc.Source)
	}
	if dc.Ended != "" {
		attrs = append(attrs, "ended", dc.Ended)
	}
	length, kind, parseErr, first := argumentsFacts(call.Arguments)
	attrs = append(attrs, "arguments_bytes", length, "arguments_kind", kind)
	if parseErr != "" {
		attrs = append(attrs, "arguments_parse_error", parseErr)
	}
	if first != "" {
		attrs = append(attrs, "arguments_first_byte", first)
	}
	var m ToolCallMismatch
	if errors.As(err, &m) {
		if s := boundedNames(m.Unknown); s != "" {
			attrs = append(attrs, "unknown_arguments", s)
		}
		if s := boundedNames(m.Missing); s != "" {
			attrs = append(attrs, "missing_arguments", s)
		}
	}
	return attrs
}

// LogDroppedFuncCall logs a tool call dropped by validation, err being what
// ValidateFuncCall returned for it. The line says why the call did not fit
// (see droppedCallAttrs) and never carries argument values.
func LogDroppedFuncCall(call FuncCallResults, err error, dc DropContext) {
	xlog.Warn("dropping a tool call that does not fit the request's tools", droppedCallAttrs(call, err, dc)...)
}

// LogForwardedFuncCall logs a tool call to a declared tool whose arguments
// do not fit the schema and that is returned to the client unchanged. The
// line carries the same facts as LogDroppedFuncCall.
func LogForwardedFuncCall(call FuncCallResults, err error, dc DropContext) {
	xlog.Warn("returning a tool call whose arguments do not fit the request's tools", droppedCallAttrs(call, err, dc)...)
}

func allowsExtraProperties(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case map[string]any:
		return true
	default:
		return false
	}
}

func requiredNames(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, r := range x {
			if s, ok := r.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
