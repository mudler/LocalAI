package functions

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// TaggedXMLFormat is the name of the tool-call format that MiniCPM-o 5.x and
// the Qwen3-Coder family write:
//
//	<tool_call>
//	<function=get_weather>
//	<parameter=city>
//	Rome
//	</parameter>
//	</function>
//	</tool_call>
//
// A model config selects it with `function.xml_format_preset: tagged-xml`. A
// backend selects it by reporting `tool_format.format_type = "tagged-xml"` in
// its ModelMetadataResponse. Unlike the generic XML presets, this format has a
// dedicated parser (ParseTaggedXML) that keeps every parameter value as the
// model wrote it, so the schema of the tool can decide its type
// (CoerceArguments), and that never returns a call that is not closed.
const TaggedXMLFormat = "tagged-xml"

const (
	txCallOpen   = "<tool_call>"
	txCallClose  = "</tool_call>"
	txFuncOpen   = "<function="
	txFuncClose  = "</function>"
	txParamOpen  = "<parameter="
	txParamClose = "</parameter>"
)

// UsesTaggedXML reports whether the config selects the tagged-xml format,
// by preset name or by the format type a backend reported.
func UsesTaggedXML(cfg FunctionsConfig) bool {
	if cfg.XMLFormatPreset == TaggedXMLFormat {
		return true
	}
	return cfg.ToolFormatMarkers != nil && cfg.ToolFormatMarkers.FormatType == TaggedXMLFormat
}

// TaggedXMLResult is the outcome of ParseTaggedXML.
type TaggedXMLResult struct {
	// Calls holds the complete calls, in order. A call is complete when its
	// </function> tag arrived.
	Calls []FuncCallResults
	// Content is the text outside the calls, before, between and after them,
	// trimmed. A block that is not a call (malformed, or still open at the end
	// of the text) stays in Content as written.
	Content string
	// Pending is true when the text ends inside a call that is not closed yet.
	Pending bool
}

// ParseTaggedXML reads the calls of the tagged-xml format from text. It never
// fails: output that does not hold a well-formed call is returned as Content.
//
// A parameter value is the text between the tags, without the one newline
// that follows the opening tag and the one that precedes the closing tag.
// Values that are JSON numbers, booleans, null, objects or arrays (and the
// Python spellings True, False and None that the chat template writes) become
// JSON values with their literal text kept; everything else becomes a JSON
// string. CoerceArguments then fits the values to the schema of the tool.
func ParseTaggedXML(s string) TaggedXMLResult {
	var res TaggedXMLResult
	var content strings.Builder
	pos := 0
	for pos < len(s) {
		start := nextTaggedStart(s, pos)
		if start < 0 {
			content.WriteString(s[pos:])
			break
		}
		content.WriteString(s[pos:start])
		calls, end, state := parseTaggedBlock(s, start)
		switch state {
		case blockOK:
			res.Calls = append(res.Calls, calls...)
			pos = end
		case blockOpen:
			res.Pending = true
			content.WriteString(s[start:])
			pos = len(s)
		default: // not a call: keep the tag as text and go on after it
			tag := txCallOpen
			if !strings.HasPrefix(s[start:], txCallOpen) {
				tag = txFuncOpen
			}
			content.WriteString(tag)
			pos = start + len(tag)
		}
	}
	res.Content = strings.TrimSpace(content.String())
	return res
}

func nextTaggedStart(s string, from int) int {
	a := strings.Index(s[from:], txCallOpen)
	b := strings.Index(s[from:], txFuncOpen)
	switch {
	case a < 0 && b < 0:
		return -1
	case a < 0:
		return from + b
	case b < 0:
		return from + a
	}
	return from + min(a, b)
}

type blockState int

const (
	blockOK blockState = iota
	blockOpen
	blockInvalid
)

// isPrefixOfAny reports whether the non-empty rest is the start of one of the
// tags, cut by the end of the text.
func isPrefixOfAny(rest string, tags ...string) bool {
	for _, t := range tags {
		if len(rest) < len(t) && strings.HasPrefix(t, rest) {
			return true
		}
	}
	return false
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i
}

// parseTaggedBlock parses one <tool_call> block, or one bare <function=...>
// block, that starts at s[start:].
func parseTaggedBlock(s string, start int) ([]FuncCallResults, int, blockState) {
	i := start
	wrapped := strings.HasPrefix(s[i:], txCallOpen)
	if wrapped {
		i += len(txCallOpen)
	}
	var calls []FuncCallResults
	for {
		i = skipSpace(s, i)
		rest := s[i:]
		if len(calls) > 0 && !strings.HasPrefix(rest, txFuncOpen) {
			break
		}
		if !strings.HasPrefix(rest, txFuncOpen) {
			if rest == "" || isPrefixOfAny(rest, txFuncOpen) {
				return nil, 0, blockOpen
			}
			return nil, 0, blockInvalid
		}
		call, end, state := parseTaggedFunction(s, i)
		if state != blockOK {
			return nil, 0, state
		}
		calls = append(calls, call)
		i = end
		if !wrapped {
			return calls, i, blockOK
		}
	}
	// The closing tag of the block. A model that forgets it still made a call.
	j := skipSpace(s, i)
	if strings.HasPrefix(s[j:], txCallClose) {
		i = j + len(txCallClose)
	} else if s[j:] == "" || isPrefixOfAny(s[j:], txCallClose) {
		i = len(s)
	}
	return calls, i, blockOK
}

// parseTaggedFunction parses <function=NAME> ... </function> at s[i:].
func parseTaggedFunction(s string, i int) (FuncCallResults, int, blockState) {
	i += len(txFuncOpen)
	gt := strings.IndexByte(s[i:], '>')
	if gt < 0 {
		if strings.ContainsAny(s[i:], "<\n") {
			return FuncCallResults{}, 0, blockInvalid
		}
		return FuncCallResults{}, 0, blockOpen
	}
	name := strings.TrimSpace(s[i : i+gt])
	if name == "" || strings.ContainsAny(name, "<\n\r\t ") {
		return FuncCallResults{}, 0, blockInvalid
	}
	i += gt + 1

	var keys []string
	values := map[string]json.RawMessage{}
	for {
		i = skipSpace(s, i)
		rest := s[i:]
		switch {
		case strings.HasPrefix(rest, txFuncClose):
			return FuncCallResults{Name: name, Arguments: taggedArguments(keys, values)}, i + len(txFuncClose), blockOK
		case strings.HasPrefix(rest, txParamOpen):
			j := i + len(txParamOpen)
			gt := strings.IndexByte(s[j:], '>')
			if gt < 0 {
				if strings.ContainsAny(s[j:], "<\n") {
					return FuncCallResults{}, 0, blockInvalid
				}
				return FuncCallResults{}, 0, blockOpen
			}
			key := strings.TrimSpace(s[j : j+gt])
			if key == "" || strings.ContainsAny(key, "<\n\r") {
				return FuncCallResults{}, 0, blockInvalid
			}
			j += gt + 1
			end := strings.Index(s[j:], txParamClose)
			if end < 0 {
				return FuncCallResults{}, 0, blockOpen
			}
			if _, seen := values[key]; !seen {
				keys = append(keys, key)
			}
			values[key] = taggedValue(s[j : j+end])
			i = j + end + len(txParamClose)
		case rest == "" || isPrefixOfAny(rest, txFuncClose, txParamOpen):
			return FuncCallResults{}, 0, blockOpen
		default:
			return FuncCallResults{}, 0, blockInvalid
		}
	}
}

// taggedValue turns the text of a parameter into a JSON value.
func taggedValue(text string) json.RawMessage {
	text = strings.TrimPrefix(text, "\r")
	text = strings.TrimPrefix(text, "\n")
	text = strings.TrimSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\r")
	trimmed := strings.TrimSpace(text)
	switch trimmed {
	case "True":
		return json.RawMessage("true")
	case "False":
		return json.RawMessage("false")
	case "None":
		return json.RawMessage("null")
	}
	if trimmed != "" && json.Valid([]byte(trimmed)) {
		switch trimmed[0] {
		case '{', '[':
			var b bytes.Buffer
			if json.Compact(&b, []byte(trimmed)) == nil {
				return b.Bytes()
			}
		case '"':
			// A quoted string is text that happens to start with a quote.
		default:
			return json.RawMessage(trimmed) // number, true, false, null
		}
	}
	return marshalPlain(text)
}

// marshalPlain is json.Marshal without the HTML escaping: a model answer that
// holds "<" or "&" keeps those bytes.
func marshalPlain(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return nil
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

func taggedArguments(keys []string, values map[string]json.RawMessage) string {
	var b bytes.Buffer
	b.WriteByte('{')
	for n, k := range keys {
		if n > 0 {
			b.WriteByte(',')
		}
		b.Write(marshalPlain(k))
		b.WriteByte(':')
		b.Write(values[k])
	}
	b.WriteByte('}')
	return b.String()
}

// TaggedXMLContentFilter holds back the part of a streamed answer that may be
// the start of a tool call, so a client never sees half a tag as content.
//
// Push returns the text that is safe to send. Text that could still turn into
// "<tool_call>" or "<function=" is kept until the next token decides it. From
// the first complete tag on, Push returns nothing: the rest of the answer is
// the call. Flush returns the held text once the answer ended without a call.
type TaggedXMLContentFilter struct {
	held   string
	inCall bool
}

// InCall reports whether a call tag was seen.
func (f *TaggedXMLContentFilter) InCall() bool { return f.inCall }

// Reset forgets the state, for a retried generation.
func (f *TaggedXMLContentFilter) Reset() { *f = TaggedXMLContentFilter{} }

// Push adds a token of the answer and returns the text to send now.
func (f *TaggedXMLContentFilter) Push(token string) string {
	if f.inCall {
		return ""
	}
	buf := f.held + token
	f.held = ""
	if at := nextTaggedStart(buf, 0); at >= 0 {
		f.inCall = true
		return buf[:at]
	}
	keep := 0
	for _, tag := range []string{txCallOpen, txFuncOpen} {
		for k := min(len(tag)-1, len(buf)); k > keep; k-- {
			if strings.HasSuffix(buf, tag[:k]) {
				keep = k
				break
			}
		}
	}
	f.held = buf[len(buf)-keep:]
	return buf[:len(buf)-keep]
}

// Flush returns the held text. It is empty when the answer holds a call.
func (f *TaggedXMLContentFilter) Flush() string {
	if f.inCall {
		return ""
	}
	out := f.held
	f.held = ""
	return out
}

// CoerceArguments fits the argument values of a call to the JSON schema of
// the declared tool. A text model writes every value as text, and the parser
// guesses: "42" becomes the number 42 even when the parameter is a string, and
// "[1, 2]" stays a string when the parameter is an array. The schema decides:
//
//   - a value of a type the schema does not allow, and the schema allows a
//     string: the literal text of the value becomes the string;
//   - a string value, and the schema allows no string: it is read as the
//     number, boolean, null, object or array the schema allows, when it is one.
//
// Values that already fit, unknown parameters, tools without a schema and
// arguments that are not a JSON object are left alone. The call is returned
// unchanged when nothing needs fixing.
func CoerceArguments(call FuncCallResults, declared Functions) FuncCallResults {
	var fn *Function
	for i := range declared {
		if declared[i].Name == call.Name {
			fn = &declared[i]
			break
		}
	}
	if fn == nil {
		return call
	}
	props, ok := fn.Parameters["properties"].(map[string]any)
	if !ok {
		return call
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil || args == nil {
		return call
	}
	changed := false
	for k, raw := range args {
		prop, ok := props[k].(map[string]any)
		if !ok {
			continue
		}
		allowed := schemaTypes(prop)
		if len(allowed) == 0 {
			continue
		}
		if fixed, ok := coerceValue(raw, allowed); ok {
			args[k] = fixed
			changed = true
		}
	}
	if !changed {
		return call
	}
	b := marshalPlain(args)
	if b == nil {
		return call
	}
	call.Arguments = string(b)
	return call
}

func schemaTypes(prop map[string]any) map[string]bool {
	out := map[string]bool{}
	switch t := prop["type"].(type) {
	case string:
		out[t] = true
	case []any:
		for _, v := range t {
			if s, ok := v.(string); ok {
				out[s] = true
			}
		}
	}
	return out
}

func jsonKind(raw json.RawMessage) string {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return ""
	}
	switch t[0] {
	case '"':
		return "string"
	case '{':
		return "object"
	case '[':
		return "array"
	case 't', 'f':
		return "boolean"
	case 'n':
		return "null"
	}
	if bytes.ContainsAny(t, ".eE") {
		return "number"
	}
	return "integer"
}

func coerceValue(raw json.RawMessage, allowed map[string]bool) (json.RawMessage, bool) {
	kind := jsonKind(raw)
	if kind == "" || allowed[kind] || (kind == "integer" && allowed["number"]) {
		return nil, false
	}
	if kind != "string" {
		if allowed["string"] {
			return marshalPlain(string(bytes.TrimSpace(raw))), true
		}
		return nil, false
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return nil, false
	}
	t := strings.TrimSpace(text)
	if t == "" {
		return nil, false
	}
	switch {
	case allowed["integer"], allowed["number"]:
		if json.Valid([]byte(t)) && (t[0] == '-' || (t[0] >= '0' && t[0] <= '9')) {
			if allowed["number"] {
				return json.RawMessage(t), true
			}
			if _, err := strconv.ParseInt(t, 10, 64); err == nil {
				return json.RawMessage(t), true
			}
		}
	}
	if allowed["boolean"] {
		switch strings.ToLower(t) {
		case "true":
			return json.RawMessage("true"), true
		case "false":
			return json.RawMessage("false"), true
		}
	}
	if allowed["null"] && (t == "null" || t == "None") {
		return json.RawMessage("null"), true
	}
	if (allowed["object"] && t[0] == '{') || (allowed["array"] && t[0] == '[') {
		if json.Valid([]byte(t)) {
			var b bytes.Buffer
			if json.Compact(&b, []byte(t)) == nil {
				return b.Bytes(), true
			}
		}
	}
	return nil, false
}
