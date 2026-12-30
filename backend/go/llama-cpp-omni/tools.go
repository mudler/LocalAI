package main

// Tool calls of a chat request (turn-based session).
//
// The fork parses tool calls only in its full-duplex FC sessions, where its
// own template renders the tools and the server sends response.tool_call.*
// events. A turn-based session (the one a chat request uses) has no tool
// path: the server takes only messages. So for a chat with tools the backend
// writes the tools into the system message with the same text the fork's FC
// template uses (fc_render_tool_system_block in tools/omni/omni_fc.cpp) and
// parses the same call markup out of the reply:
//
//	<function name="NAME"><param name="P">value</param></function>
//
// optionally inside <tool_call>...</tool_call>. A value may be a CDATA
// section. The parsed calls go back as ChatDelta tool calls, so LocalAI's
// own tool parser does not run on this backend's replies.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
)

const toolPreamble = "You are provided with function signatures within <tools></tools> XML tags:\n"

const toolGuidelines = "\nTool usage guidelines:\n" +
	"- You may call zero or more functions. If no function calls are needed, " +
	"just answer normally and do not include any <function ... </function>.\n" +
	"- When calling a function, return an XML object within <function ... </function> using:\n" +
	"<function name=\"function-name\"><param name=\"param-name\">param-value</param></function>\n" +
	"- param-value may be multi-line. If it contains <, & or newline characters, " +
	"wrap it in a CDATA block: " +
	"<param name=\"param-name\"><![CDATA[...multi-line value...]]></param>"

// toolDef is the part of an OpenAI tool definition the parser needs.
type toolDef struct {
	Type     string `json:"type"`
	Function struct {
		Name       string `json:"name"`
		Parameters struct {
			Properties map[string]struct {
				Type any `json:"type"`
			} `json:"properties"`
		} `json:"parameters"`
	} `json:"function"`
}

// parseTools reads the tools of a request. Entries without a function name
// are dropped.
func parseTools(raw string) ([]toolDef, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil, nil
	}
	var defs []toolDef
	if err := json.Unmarshal([]byte(raw), &defs); err != nil {
		return nil, fmt.Errorf("%s: tools are not a JSON array of tool definitions: %w", backendName, err)
	}
	out := defs[:0]
	for _, d := range defs {
		if d.Function.Name != "" {
			out = append(out, d)
		}
	}
	return out, nil
}

// toolSystemBlock is the fork's tool block for raw, the request's tools
// JSON, with the definitions written the way Python's json.dumps writes them
// (", " and ": " separators, key order kept), as the fork does.
func toolSystemBlock(raw string) (string, error) {
	defs, err := pythonJSON([]byte(raw))
	if err != nil {
		return "", err
	}
	return toolPreamble + "<tools>\n" + defs + "\n</tools>\n" + toolGuidelines, nil
}

// pythonJSON rewrites a JSON document with Python's default separators,
// keeping the key order.
func pythonJSON(raw []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var b strings.Builder
	type frame struct {
		obj   bool
		first bool
		key   bool // the next token of an object is a key
	}
	var stack []frame
	for {
		tok, err := dec.Token()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			return "", fmt.Errorf("%s: tools: %w", backendName, err)
		}
		if len(stack) > 0 {
			top := &stack[len(stack)-1]
			isEnd := tok == json.Delim('}') || tok == json.Delim(']')
			if !isEnd {
				if top.obj {
					if top.key {
						if !top.first {
							b.WriteString(", ")
						}
						top.first = false
					}
				} else {
					if !top.first {
						b.WriteString(", ")
					}
					top.first = false
				}
			}
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{':
				b.WriteByte('{')
				stack = append(stack, frame{obj: true, first: true, key: true})
				continue
			case '[':
				b.WriteByte('[')
				stack = append(stack, frame{first: true})
				continue
			default:
				b.WriteByte(byte(v))
				stack = stack[:len(stack)-1]
			}
		case string:
			e, _ := json.Marshal(v)
			// Python's ensure_ascii=False and json.Marshal agree except for
			// the HTML escapes, which json.Marshal adds.
			e = bytes.ReplaceAll(e, []byte(`\u003c`), []byte("<"))
			e = bytes.ReplaceAll(e, []byte(`\u003e`), []byte(">"))
			e = bytes.ReplaceAll(e, []byte(`\u0026`), []byte("&"))
			b.Write(e)
			if len(stack) > 0 && stack[len(stack)-1].obj && stack[len(stack)-1].key {
				b.WriteString(": ")
				stack[len(stack)-1].key = false
				continue
			}
		case json.Number:
			b.WriteString(v.String())
		case bool:
			b.WriteString(strconv.FormatBool(v))
		case nil:
			b.WriteString("null")
		}
		// A value inside an object: the next token is a key again.
		if len(stack) > 0 && stack[len(stack)-1].obj {
			stack[len(stack)-1].key = true
		}
	}
	return b.String(), nil
}

// renderToolCalls turns the tool calls of an assistant message (OpenAI JSON)
// back into the markup the model writes, so the history reads as the model
// would have produced it.
func renderToolCalls(raw string) string {
	var calls []struct {
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	if json.Unmarshal([]byte(raw), &calls) != nil {
		return ""
	}
	var b strings.Builder
	for _, c := range calls {
		if c.Function.Name == "" {
			continue
		}
		args := map[string]json.RawMessage{}
		_ = json.Unmarshal([]byte(c.Function.Arguments), &args)
		keys := orderedKeys([]byte(c.Function.Arguments))
		b.WriteString(`<tool_call><function name="` + html.EscapeString(c.Function.Name) + `">`)
		for _, k := range keys {
			v := args[k]
			var s string
			if json.Unmarshal(v, &s) != nil {
				s = string(v)
			}
			b.WriteString(`<param name="` + html.EscapeString(k) + `">`)
			if strings.ContainsAny(s, "<&\n") && !strings.Contains(s, "]]>") {
				b.WriteString("<![CDATA[" + s + "]]>")
			} else {
				b.WriteString(html.EscapeString(s))
			}
			b.WriteString("</param>")
		}
		b.WriteString("</function></tool_call>")
	}
	return b.String()
}

// orderedKeys lists the top-level keys of a JSON object in order.
func orderedKeys(raw []byte) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var keys []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return keys
		}
		k, _ := t.(string)
		keys = append(keys, k)
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return keys
		}
	}
	return keys
}

// parsedCall is one tool call found in a reply.
type parsedCall struct {
	Name      string
	Arguments string // a JSON object
}

var (
	functionRE = regexp.MustCompile(`(?s)<function\s+name="([^"]*)"\s*>(.*?)</function>`)
	paramRE    = regexp.MustCompile(`(?s)<param\s+name="([^"]*)"\s*(/>|>(.*?)</param>)`)
)

// parseToolCalls finds the calls in text and returns them with the text
// that remains once the markup is removed. A name that no tool declares is
// left in the text.
func parseToolCalls(text string, tools []toolDef) ([]parsedCall, string) {
	types := map[string]map[string]string{}
	for _, t := range tools {
		props := map[string]string{}
		for k, p := range t.Function.Parameters.Properties {
			switch v := p.Type.(type) {
			case string:
				props[k] = v
			case []any:
				for _, x := range v {
					if s, ok := x.(string); ok && s != "null" {
						props[k] = s
						break
					}
				}
			}
		}
		types[t.Function.Name] = props
	}
	var calls []parsedCall
	rest := functionRE.ReplaceAllStringFunc(text, func(m string) string {
		sub := functionRE.FindStringSubmatch(m)
		name := html.UnescapeString(sub[1])
		props, ok := types[name]
		if !ok {
			return m
		}
		args := map[string]any{}
		var order []string
		for _, p := range paramRE.FindAllStringSubmatch(sub[2], -1) {
			k := html.UnescapeString(p[1])
			v := p[3]
			if strings.HasPrefix(strings.TrimSpace(v), "<![CDATA[") {
				v = strings.TrimSpace(v)
				v = strings.TrimSuffix(strings.TrimPrefix(v, "<![CDATA["), "]]>")
			} else {
				v = html.UnescapeString(v)
			}
			if _, seen := args[k]; !seen {
				order = append(order, k)
			}
			args[k] = typedParam(v, props[k])
		}
		calls = append(calls, parsedCall{Name: name, Arguments: marshalOrdered(order, args)})
		return ""
	})
	rest = strings.ReplaceAll(rest, "<tool_call>", "")
	rest = strings.ReplaceAll(rest, "</tool_call>", "")
	if len(calls) == 0 {
		return nil, text
	}
	return calls, strings.TrimSpace(rest)
}

// typedParam converts a parameter to the type its schema declares, as the
// fork's FcParamType does; a value that does not parse stays a string.
func typedParam(v, typ string) any {
	switch typ {
	case "", "string":
		return v
	}
	var out any
	if json.Unmarshal([]byte(strings.TrimSpace(v)), &out) == nil {
		return out
	}
	return v
}

func marshalOrdered(order []string, m map[string]any) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range order {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		vb, _ := json.Marshal(m[k])
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return b.String()
}

// callMarkers start the markup of a call; text from the first of them on is
// held back while a reply streams.
var callMarkers = []string{"<tool_call>", "<function"}

// toolSplitter streams the text of a reply with tools: text before any call
// markup goes out at once, the markup and what follows it are kept for the
// parse at the end.
type toolSplitter struct {
	pending  string
	captured strings.Builder
	capture  bool
}

// write takes a delta and returns the text that can go out now.
func (s *toolSplitter) write(delta string) string {
	if s.capture {
		s.captured.WriteString(delta)
		return ""
	}
	s.pending += delta
	idx := -1
	for _, m := range callMarkers {
		if i := strings.Index(s.pending, m); i >= 0 && (idx < 0 || i < idx) {
			idx = i
		}
	}
	if idx >= 0 {
		out := s.pending[:idx]
		s.captured.WriteString(s.pending[idx:])
		s.pending = ""
		s.capture = true
		return out
	}
	// Hold back a tail that may be the start of a marker.
	hold := 0
	for _, m := range callMarkers {
		for n := min(len(m)-1, len(s.pending)); n > hold; n-- {
			if strings.HasSuffix(s.pending, m[:n]) {
				hold = n
				break
			}
		}
	}
	out := s.pending[:len(s.pending)-hold]
	s.pending = s.pending[len(s.pending)-hold:]
	return out
}

// held is the text kept back so far.
func (s *toolSplitter) held() string { return s.pending + s.captured.String() }
