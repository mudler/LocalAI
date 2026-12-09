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
func ValidatesToolCalls(grammar string, cfg FunctionsConfig, declared Functions) bool {
	return grammar == "" && !cfg.DisableToolCallValidation && len(declared) > 0
}

// SplitFuncCalls separates the calls that fit the declared functions from
// the ones that do not, logging why each one was dropped. Calls named
// noAction (the "just answer" sentinel) always count as valid: they are
// never sent as tool calls.
//
// Calls for which serverSide (may be nil) reports true are kept unchecked.
// LocalAI runs those tools itself (MCP and add-on tools): the executor
// refuses bad arguments and hands the error back to the model, which can
// then try again, where dropping the call would end the turn.
func SplitFuncCalls(calls []FuncCallResults, declared Functions, noAction string, serverSide func(name string) bool) (valid, dropped []FuncCallResults) {
	return SplitFuncCallsFor(DropContext{}, calls, declared, noAction, serverSide)
}

// SplitFuncCallsFor is SplitFuncCalls with the facts about the response that
// the drop log line carries (see DropContext).
func SplitFuncCallsFor(dc DropContext, calls []FuncCallResults, declared Functions, noAction string, serverSide func(name string) bool) (valid, dropped []FuncCallResults) {
	valid = make([]FuncCallResults, 0, len(calls))
	for _, c := range calls {
		if noAction != "" && c.Name == noAction {
			valid = append(valid, c)
			continue
		}
		if serverSide != nil && serverSide(c.Name) {
			valid = append(valid, c)
			continue
		}
		if err := ValidateFuncCall(c, declared); err != nil {
			LogDroppedFuncCall(c, err, dc)
			dropped = append(dropped, c)
			continue
		}
		valid = append(valid, c)
	}
	return valid, dropped
}

// FilterValidFuncCalls returns the calls SplitFuncCalls keeps. With no
// declared functions there is nothing to check against, and calls are
// returned unchanged.
func FilterValidFuncCalls(calls []FuncCallResults, declared Functions, noAction string) []FuncCallResults {
	if len(declared) == 0 || len(calls) == 0 {
		return calls
	}
	valid, _ := SplitFuncCalls(calls, declared, noAction, nil)
	return valid
}

// DroppedCallsText renders dropped calls the way a model writes a JSON tool
// call, one per line, for a response that answers with the model's text
// instead of the calls. It is needed when the calls came from llama.cpp's
// autoparser: the text they were parsed from is not in the response.
func DroppedCallsText(dropped []FuncCallResults) string {
	lines := make([]string, 0, len(dropped))
	for _, c := range dropped {
		args := json.RawMessage(strings.TrimSpace(c.Arguments))
		if len(args) == 0 || !json.Valid(args) {
			b, _ := json.Marshal(c.Arguments)
			args = b
		}
		b, err := json.Marshal(struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}{c.Name, args})
		if err != nil {
			continue
		}
		lines = append(lines, string(b))
	}
	return strings.Join(lines, "\n")
}

// AnswerText is the text a response carries when every tool call was
// dropped: content already known to the caller, followed by the dropped
// calls rendered as text when they came from the autoparser (fromDeltas),
// whose source text is not in the response. For calls parsed from text,
// content is returned unchanged: that text already holds them.
func AnswerText(content string, dropped []FuncCallResults, fromDeltas bool) string {
	if !fromDeltas || len(dropped) == 0 {
		return content
	}
	calls := DroppedCallsText(dropped)
	if strings.TrimSpace(content) == "" {
		return calls
	}
	return strings.TrimRight(content, "\n") + "\n" + calls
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
