// SPDX-License-Identifier: MIT

// Package toolargs validates the arguments of an add-on tool call against the
// tool definition of the verified manifest. A model's call and a person's own
// UI action are validated by the same code, so one tool schema is one rule.
// The package decides nothing about authority: it only checks shape.
package toolargs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var (
	// ErrForbiddenArgument means the arguments carry a field that stands for
	// identity, authority or approval.
	ErrForbiddenArgument = errors.New("addon tool arguments carry a reserved field")
	// ErrInvalid means the arguments are not what the tool schema declares.
	ErrInvalid = errors.New("addon tool arguments are invalid")
)

// MaxArgumentBytes bounds the arguments of one call as the add-on receives
// them, with the tool key the host adds. It equals the payload
// limit of the add-on contract, so a tool that takes an inline dataset of up to
// 900 KiB can be called by a model.
const MaxArgumentBytes = 1 << 20

var resourceID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

var conversationPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// ValidConversationID reports whether id has the shape of a conversation
// identifier: the namespace of one user's selections.
func ValidConversationID(id string) bool { return conversationPattern.MatchString(id) }

// ValidResourceID reports whether id has the shape of a resource identifier.
func ValidResourceID(id string) bool { return resourceID.MatchString(id) }

// ActionResourceID is the resource ID under which an action tool keeps the
// state of one conversation. Conversation IDs are random hex, mixed case or
// longer than a resource ID may be, so they cannot ride in a resource ID as
// they are. The result is a function of the conversation ID alone (stable
// across calls and restarts), valid for ValidResourceID, and two distinct
// conversations get distinct IDs (SHA-256, 248 bits kept). It is a key, never
// authority.
func ActionResourceID(conversationID string) string {
	sum := sha256.Sum256([]byte(conversationID))
	return "c-" + hex.EncodeToString(sum[:])[:62]
}

// maxProblems bounds how many problems one refusal lists, so a bad call gets a
// short message and not a flood.
const maxProblems = 3

// maxKeyRunes bounds how much of an unknown property name a message repeats.
const maxKeyRunes = 40

// invalidError is a refusal that tells the model what to fix. It satisfies
// errors.Is(err, ErrInvalid), so the outcome class stays invalid_arguments.
// The text names tools, properties, limits and lengths. It never repeats an
// argument value, and it holds no braces, which the chat strips from refusals.
type invalidError struct{ msg string }

func (e *invalidError) Error() string { return e.msg }

func (e *invalidError) Is(target error) bool { return target == ErrInvalid }

func refuse(tool string, problems ...string) error {
	var b strings.Builder
	b.WriteString("Tool ")
	b.WriteString(tool)
	b.WriteString(" refused the arguments. ")
	for i, p := range problems {
		if i == maxProblems {
			b.WriteString("More problems are not shown. ")
			break
		}
		b.WriteString(p)
		b.WriteString(" ")
	}
	b.WriteString("Fix the call and send it again.")
	return &invalidError{msg: b.String()}
}

// keyName makes an unknown property name safe to show: short and with no braces.
func keyName(k string) string {
	r := []rune(k)
	if len(r) > maxKeyRunes {
		r = append(r[:maxKeyRunes], '.', '.', '.')
	}
	return strings.Map(func(c rune) rune {
		if c == '{' || c == '}' || c < ' ' {
			return '?'
		}
		return c
	}, string(r))
}

// Bind validates the model's arguments against the manifest schema
// and returns the resource ID and the argument object the owner receives. The
// resource is taken out of the object; the tool name is put in by the host.
func Bind(tool string, parameters map[string]any, raw json.RawMessage, omitResource bool) (string, json.RawMessage, error) {
	if len(raw) == 0 {
		return "", nil, refuse(tool, "The arguments are empty. Send one JSON object.")
	}
	if len(raw) > MaxArgumentBytes {
		return "", nil, refuse(tool, fmt.Sprintf("The arguments are %d bytes. The most allowed is %d bytes. Send less data.", len(raw), MaxArgumentBytes))
	}
	if gateway.CheckToolArguments(raw) != nil {
		return "", nil, refuse(tool, "The arguments are not one valid JSON object. Send one object, with no repeated property and no text after it.")
	}
	var in map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil {
		return "", nil, refuse(tool, "The arguments are not one valid JSON object. Send one object, with no repeated property and no text after it.")
	}
	// Identity, role, approval and operation fields are refused first and by
	// name, whatever the schema declares.
	for k := range in {
		if contract.ForbiddenToolProperty(k) {
			return "", nil, ErrForbiddenArgument
		}
	}
	props, _ := parameters["properties"].(map[string]any)
	names := make([]string, 0, len(props))
	for k := range props {
		names = append(names, k)
	}
	sort.Strings(names)
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var problems []string
	badKey := map[string]bool{}
	for _, k := range keys {
		spec, ok := props[k].(map[string]any)
		if !ok {
			if len(names) == 0 {
				problems = append(problems, fmt.Sprintf("Property %q is not known. This tool takes no properties.", keyName(k)))
			} else {
				problems = append(problems, fmt.Sprintf("Property %q is not known. Use only these properties: %s.", keyName(k), strings.Join(names, ", ")))
			}
			continue
		}
		if p := mismatch(k, spec, in[k]); p != "" {
			problems = append(problems, p)
			badKey[k] = true
		}
	}
	if req, ok := parameters["required"].([]any); ok {
		for _, r := range req {
			if s, _ := r.(string); s != "" {
				// A chat-bound call may leave the resource out: the owner
				// then resolves the conversation's selection.
				if s == contract.ResourceArgument && omitResource {
					continue
				}
				if _, present := in[s]; !present {
					problems = append(problems, fmt.Sprintf("Required property %q is missing.", s))
				}
			}
		}
	}
	resource := ""
	if v, ok := in[contract.ResourceArgument]; ok {
		if badKey[contract.ResourceArgument] {
			// already reported by its schema
		} else if json.Unmarshal(v, &resource) != nil || !resourceID.MatchString(resource) {
			problems = append(problems, fmt.Sprintf("Property %q is not a valid resource id. Use lowercase letters, digits and hyphens, start with a letter, at most 64 characters.", contract.ResourceArgument))
		}
	}
	if len(problems) > 0 {
		return "", nil, refuse(tool, problems...)
	}
	delete(in, contract.ResourceArgument)
	toolValue, _ := json.Marshal(tool)
	in["tool"] = toolValue
	body, err := json.Marshal(in)
	if err != nil {
		return "", nil, refuse(tool, "The arguments cannot be encoded. Send one JSON object.")
	}
	// The limit is on what the add-on receives, and the host adds the tool key.
	// Bounding the bound body keeps it within the payload limit of the
	// contract, so a call that Bind accepts is never refused later for size.
	if len(body) > MaxArgumentBytes {
		return "", nil, refuse(tool, fmt.Sprintf("The arguments are %d bytes with the tool key. The most allowed is %d bytes. Send less data.", len(body), MaxArgumentBytes))
	}
	return resource, body, nil
}

// mismatch checks the top-level type, enum and size keywords of one property.
// Nested structure is the add-on's to validate: it owns the typed operation.
// It returns a sentence that names the property and the rule, or "" when the
// value is fine. The sentence holds lengths and limits, never the value.
func mismatch(name string, spec map[string]any, v json.RawMessage) string {
	typ, _ := spec["type"].(string)
	var x any
	d := json.NewDecoder(strings.NewReader(string(v)))
	d.UseNumber()
	if d.Decode(&x) != nil {
		return fmt.Sprintf("Property %q is not valid JSON.", name)
	}
	wrong := fmt.Sprintf("Property %q must be %s.", name, article(typ))
	switch typ {
	case "":
	case "string":
		s, ok := x.(string)
		if !ok {
			return wrong
		}
		n := int64(len([]rune(s)))
		if hi, ok := number(spec["maxLength"]); ok && n > hi {
			return fmt.Sprintf("Property %q has %d characters. The most allowed is %d.", name, n, hi)
		}
		if lo, ok := number(spec["minLength"]); ok && n < lo {
			return fmt.Sprintf("Property %q has %d characters. The least allowed is %d.", name, n, lo)
		}
		if en, ok := spec["enum"].([]any); ok && !slices.Contains(en, any(s)) {
			return fmt.Sprintf("Property %q must be one of: %s.", name, enumList(en))
		}
	case "integer", "number":
		n, ok := x.(json.Number)
		if !ok {
			return wrong
		}
		f, err := n.Float64()
		if err != nil || (typ == "integer" && strings.ContainsAny(n.String(), ".eE")) {
			return wrong
		}
		if lo, ok := number(spec["minimum"]); ok && f < float64(lo) {
			return fmt.Sprintf("Property %q is below the least allowed, %d.", name, lo)
		}
		if hi, ok := number(spec["maximum"]); ok && f > float64(hi) {
			return fmt.Sprintf("Property %q is above the most allowed, %d.", name, hi)
		}
	case "boolean":
		if _, ok := x.(bool); !ok {
			return wrong
		}
	case "array":
		list, ok := x.([]any)
		if !ok {
			return wrong
		}
		if hi, ok := number(spec["maxItems"]); ok && int64(len(list)) > hi {
			return fmt.Sprintf("Property %q has %d items. The most allowed is %d.", name, len(list), hi)
		}
		if lo, ok := number(spec["minItems"]); ok && int64(len(list)) < lo {
			return fmt.Sprintf("Property %q has %d items. The least allowed is %d.", name, len(list), lo)
		}
	case "object":
		if _, ok := x.(map[string]any); !ok {
			return wrong
		}
	default:
		return fmt.Sprintf("Property %q has a type that this tool does not accept.", name)
	}
	return ""
}

func article(typ string) string {
	switch typ {
	case "integer", "array", "object":
		return "an " + typ
	}
	return "a " + typ
}

func enumList(en []any) string {
	out := make([]string, 0, len(en))
	for _, e := range en {
		out = append(out, fmt.Sprint(e))
	}
	return strings.Join(out, ", ")
}

func number(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok {
		return 0, false
	}
	return int64(f), true
}

// BindDefinition validates the arguments of a person-initiated call of a
// tool against its manifest definition, the same way a model's call is, and
// returns the resource ID taken out of the arguments and the argument object
// with the tool name set by the host.
func BindDefinition(d contract.ToolDefinition, raw json.RawMessage) (string, json.RawMessage, error) {
	if contract.ValidateDefinitionSchema(d) != nil {
		return "", nil, ErrInvalid
	}
	var params map[string]any
	if json.Unmarshal(d.InputSchema, &params) != nil {
		return "", nil, ErrInvalid
	}
	return Bind(d.Name, params, raw, false)
}
