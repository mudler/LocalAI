// SPDX-License-Identifier: MIT
package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// EventFeatureLevel is the feature level of typed event fields: the lifecycle
// EventOccurred and the fields, setup, detection, icon and hint of an event
// declaration. An older declaration without these fields stays valid: the host derives its fields
// from the key, the title and the anchor (see EffectiveFields).
const EventFeatureLevel uint64 = 19

// EventOccurred is the lifecycle of an event that is not about the life of a
// thing, such as a message that arrives or a job that ends. Such an event can
// start an automation. A watch cannot take it: a watch needs a key and a time.
const EventOccurred = "occurred"

// The ways an add-on finds its events.
const (
	// DetectEmit: the add-on reports the change itself, with events.emit,
	// inside a live call. It is the default.
	DetectEmit = "emit"
	// DetectWatch: the change happens outside LocalAI, and the host asks the
	// add-on for it with the /events route op EventsPollOp.
	DetectWatch = "watch"
)

// The types of an event field. A list has Items; a record, or a list of
// records, has Fields.
const (
	FieldText   = "text"
	FieldNumber = "number"
	FieldYesNo  = "yesno"
	FieldTime   = "time"
	FieldList   = "list"
	FieldRecord = "record"
)

// The kinds of a setup item of an event: what a start must choose.
const (
	// SetupConnection: one of the person's connections of the add-on.
	SetupConnection = "connection"
	// SetupChoice: one value of Choices, or of the list that events.describe
	// returns when From is SetupFromDescribe.
	SetupChoice = "choice"
	// SetupText: a short text the person types.
	SetupText = "text"
	// SetupResource: one of the resources of the add-on (capabilities.
	// resources) that the person may use. The host lists them and checks
	// the choice, so an add-on never lists the resources of another person
	// (ActionsFeatureLevel).
	SetupResource = "resource"
)

// SetupFromDescribe says that the values of a setup choice come from the add-on
// at run time (the /events route op EventsDescribeOp).
const SetupFromDescribe = "describe"

// Limits of the typed fields of an event declaration.
const (
	// MaxEventFields bounds the fields of one declaration, nested ones
	// counted.
	MaxEventFields = 64
	// MaxEventFieldDepth bounds how deep records nest.
	MaxEventFieldDepth = 3
	// MaxEventDescriptionChars bounds the description of a field or setup
	// item.
	MaxEventDescriptionChars = 200
	// MaxEventExampleBytes bounds the example of one field.
	MaxEventExampleBytes = 2048
	// MaxEventSetup bounds the setup items of one declaration.
	MaxEventSetup = 8
	// MaxEventChoices bounds the values of one setup choice.
	MaxEventChoices = 200
	// MaxEventChoiceID bounds the ID of a choice value.
	MaxEventChoiceID = 200
	// MaxEventHintChars bounds the hint of a declaration.
	MaxEventHintChars = 300
	// MaxEventMinInterval bounds minIntervalSeconds: a day.
	MaxEventMinInterval = 86400
)

// EventField declares one value of the payload of an event: where it is, its
// type, what it means and an example. The host checks every payload against
// the declared fields (see ValidateEventPayload), so a start, a condition or a
// picker can rely on the type. A path that is not declared passes through
// unchecked.
type EventField struct {
	// Path is a dot path into the payload. A field nested under a record is
	// relative to that record.
	Path string `json:"path"`
	// Type is one of FieldText, FieldNumber, FieldYesNo, FieldTime, FieldList
	// and FieldRecord. A time is RFC 3339 text, or a date alone.
	Type string `json:"type"`
	// Items is the type of the values of a list. A list of lists is not
	// allowed.
	Items string `json:"items,omitempty"`
	// Label is the short translated name of the field.
	Label Localized `json:"label"`
	// Description says in one sentence what the field holds.
	Description *Localized `json:"description,omitempty"`
	// Example is a value of the declared type. A start without real data
	// shows it, and the conformance suite checks it.
	Example json.RawMessage `json:"example,omitempty" swaggertype:"object"`
	// Fields are the fields of a record, or of each record of a list of
	// records.
	Fields []EventField `json:"fields,omitempty"`
}

// EventSetup is one choice a start of the event needs, such as the connection
// to read or the folder to watch.
type EventSetup struct {
	// Name names the choice in the setup of a start and of a request.
	Name string `json:"name"`
	// Type is SetupConnection, SetupChoice or SetupText.
	Type  string    `json:"type"`
	Label Localized `json:"label"`
	// Description says in one sentence what the choice changes.
	Description *Localized `json:"description,omitempty"`
	// From is SetupFromDescribe for a choice whose values the add-on lists at
	// run time. A choice without it lists Choices.
	From string `json:"from,omitempty"`
	// Choices are the fixed values of a choice.
	Choices []EventChoice `json:"choices,omitempty"`
	// Optional says that a start may leave the choice empty.
	Optional bool `json:"optional,omitempty"`
	// Path is a dot path to a text of the payload. A start that chose a value
	// takes only the events whose text there is that value: the host filters
	// the events the add-on emits, so a start of one table does not run for a
	// row of another (ActionsFeatureLevel). Not for a connection.
	Path string `json:"path,omitempty"`
}

// usesActions reports whether the setup item uses a field of
// ActionsFeatureLevel.
func (s EventSetup) usesActions() bool { return s.Type == SetupResource || s.Path != "" }

// SetupMatches reports whether the payload doc (decoded JSON) is one that a
// start with the setup choices setup takes: for every setup item with a Path
// whose choice is not empty, the text at the path must be the choice.
// lookup reads the text at a path.
func (d EventDeclaration) SetupMatches(setup map[string]string, lookup func(path string) (string, bool)) bool {
	for _, s := range d.Setup {
		v := setup[s.Name]
		if s.Path == "" || v == "" {
			continue
		}
		got, ok := lookup(s.Path)
		if !ok || got != v {
			return false
		}
	}
	return true
}

// EventChoice is one value of a setup choice.
type EventChoice struct {
	ID    string    `json:"id"`
	Label Localized `json:"label"`
}

var (
	setupNameRE = regexp.MustCompile(`^[a-z][A-Za-z0-9_]{0,31}$`)
	iconNameRE  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
)

// ValidEventFieldType reports whether t is a field type the host knows.
func ValidEventFieldType(t string) bool {
	switch t {
	case FieldText, FieldNumber, FieldYesNo, FieldTime, FieldList, FieldRecord:
		return true
	}
	return false
}

// typedEvent reports whether a declaration uses a level-19 field.
func (d EventDeclaration) typedEvent() bool {
	return d.Lifecycle == EventOccurred || d.Icon != "" || d.FieldsVersion != 0 || len(d.Fields) > 0 || d.DynamicFields ||
		len(d.Setup) > 0 || d.Detect != "" || d.MinIntervalSeconds != 0 || d.Hint != ""
}

// usesTypedEvents reports whether a declaration of the manifest uses a
// level-19 field.
func (m Manifest) usesTypedEvents() bool {
	for _, d := range m.Capabilities.Events {
		if d.typedEvent() {
			return true
		}
	}
	return false
}

// Detection is the way the host gets the events of the declaration:
// DetectEmit unless it says DetectWatch.
func (d EventDeclaration) Detection() string {
	if d.Detect == "" {
		return DetectEmit
	}
	return d.Detect
}

// Watchable reports whether a watch (reminders for the things of an add-on)
// can take the event: it must be about a thing with a key.
func (d EventDeclaration) Watchable() bool {
	return d.Lifecycle != EventOccurred && d.Key != ""
}

// Describes reports whether the host asks the add-on for the fields or the
// setup choices of the event at run time.
func (d EventDeclaration) Describes() bool {
	if d.DynamicFields {
		return true
	}
	for _, s := range d.Setup {
		if s.From == SetupFromDescribe {
			return true
		}
	}
	return false
}

// validateTypedEvent checks the level-19 fields of one declaration.
func validateTypedEvent(d EventDeclaration, c Capabilities) error {
	if d.Icon != "" && !iconNameRE.MatchString(d.Icon) {
		return fmt.Errorf("icon must be a short lower-case icon name")
	}
	if d.Hint != "" && !plainText(d.Hint, MaxEventHintChars) {
		return fmt.Errorf("hint must be plain text of at most %d characters", MaxEventHintChars)
	}
	if d.FieldsVersion < 0 {
		return fmt.Errorf("fieldsVersion must not be negative")
	}
	if len(d.Fields) > 0 && d.FieldsVersion == 0 {
		return fmt.Errorf("fieldsVersion must be set with fields")
	}
	switch d.Detect {
	case "", DetectEmit:
		if d.MinIntervalSeconds != 0 {
			return fmt.Errorf("minIntervalSeconds is for detect %q only", DetectWatch)
		}
	case DetectWatch:
		if d.MinIntervalSeconds < 0 || d.MinIntervalSeconds > MaxEventMinInterval {
			return fmt.Errorf("minIntervalSeconds must be 0 to %d", MaxEventMinInterval)
		}
	default:
		return fmt.Errorf("detect must be %q or %q", DetectEmit, DetectWatch)
	}
	n := 0
	if err := validateEventFields(d.Fields, 1, &n); err != nil {
		return err
	}
	if len(d.Setup) > MaxEventSetup {
		return fmt.Errorf("an event has at most %d setup items", MaxEventSetup)
	}
	seen := map[string]bool{}
	for _, s := range d.Setup {
		if err := validateEventSetup(s, c); err != nil {
			return fmt.Errorf("setup %q: %w", s.Name, err)
		}
		if seen[s.Name] {
			return fmt.Errorf("setup %q is declared twice", s.Name)
		}
		seen[s.Name] = true
	}
	return nil
}

func validateEventSetup(s EventSetup, c Capabilities) error {
	if !setupNameRE.MatchString(s.Name) {
		return fmt.Errorf("the name must be a short identifier")
	}
	if !validLabel(s.Label) {
		return fmt.Errorf("label must be short plain text")
	}
	if s.Description != nil && !s.Description.valid(MaxEventDescriptionChars) {
		return fmt.Errorf("description must be plain text of at most %d characters", MaxEventDescriptionChars)
	}
	if s.Path != "" && !ValidEventPath(s.Path) {
		return fmt.Errorf("path must be a dot path into the payload")
	}
	switch s.Type {
	case SetupConnection:
		if c.Connector == nil && len(c.Credentials) == 0 {
			return fmt.Errorf("a connection needs an add-on that holds connections (a connector kind or credentials)")
		}
		if s.From != "" || len(s.Choices) > 0 {
			return fmt.Errorf("a connection has no values")
		}
		if s.Path != "" {
			return fmt.Errorf("a connection has no path")
		}
	case SetupResource:
		if c.Resources == nil {
			return fmt.Errorf("a resource needs an add-on that declares resources")
		}
		if s.From != "" || len(s.Choices) > 0 {
			return fmt.Errorf("the host lists the resources: a resource has no values")
		}
	case SetupText:
		if s.From != "" || len(s.Choices) > 0 {
			return fmt.Errorf("a text has no values")
		}
	case SetupChoice:
		switch {
		case s.From == SetupFromDescribe && len(s.Choices) > 0:
			return fmt.Errorf("a choice lists its values or takes them from describe, not both")
		case s.From != "" && s.From != SetupFromDescribe:
			return fmt.Errorf("from must be %q", SetupFromDescribe)
		case s.From == "" && len(s.Choices) == 0:
			return fmt.Errorf("a choice needs choices or from %q", SetupFromDescribe)
		}
		if err := ValidEventChoices(s.Choices); err != nil {
			return err
		}
	default:
		return fmt.Errorf("the type must be %s, %s, %s or %s", SetupConnection, SetupChoice, SetupText, SetupResource)
	}
	return nil
}

// ValidEventChoices checks the values of a setup choice.
func ValidEventChoices(cs []EventChoice) error {
	if len(cs) > MaxEventChoices {
		return fmt.Errorf("a choice has at most %d values", MaxEventChoices)
	}
	seen := map[string]bool{}
	for _, ch := range cs {
		if ch.ID == "" || len(ch.ID) > MaxEventChoiceID || strings.ContainsFunc(ch.ID, func(r rune) bool { return r < 0x20 || r == 0x7f }) || seen[ch.ID] {
			return fmt.Errorf("a choice value needs a short unique id")
		}
		seen[ch.ID] = true
		if !validLabel(ch.Label) {
			return fmt.Errorf("choice %q: label must be short plain text", ch.ID)
		}
	}
	return nil
}

func validLabel(l Localized) bool {
	return (l.Text != "" || l.ByLanguage != nil) && l.valid(MaxEventLabelChars)
}

// ValidateEventFields checks a list of field declarations, such as the dynamic
// fields that events.describe returns.
func ValidateEventFields(fs []EventField) error {
	n := 0
	return validateEventFields(fs, 1, &n)
}

func validateEventFields(fs []EventField, depth int, n *int) error {
	if depth > MaxEventFieldDepth {
		return fmt.Errorf("records nest at most %d deep", MaxEventFieldDepth)
	}
	seen := map[string]bool{}
	for _, f := range fs {
		*n++
		if *n > MaxEventFields {
			return fmt.Errorf("an event declares at most %d fields", MaxEventFields)
		}
		bad := func(format string, a ...any) error {
			return fmt.Errorf("field %q: %s", f.Path, fmt.Sprintf(format, a...))
		}
		if !ValidEventPath(f.Path) {
			return bad("path must be a dot path into the payload")
		}
		if seen[f.Path] {
			return bad("the path is declared twice")
		}
		seen[f.Path] = true
		if !ValidEventFieldType(f.Type) {
			return bad("type must be text, number, yesno, time, list or record")
		}
		if !validLabel(f.Label) {
			return bad("label must be short plain text")
		}
		if f.Description != nil && !f.Description.valid(MaxEventDescriptionChars) {
			return bad("description must be plain text of at most %d characters", MaxEventDescriptionChars)
		}
		switch {
		case f.Type == FieldList && (!ValidEventFieldType(f.Items) || f.Items == FieldList):
			return bad("a list needs items of type text, number, yesno, time or record")
		case f.Type != FieldList && f.Items != "":
			return bad("only a list has items")
		}
		record := f.Type == FieldRecord || f.Items == FieldRecord
		if !record && len(f.Fields) > 0 {
			return bad("only a record has fields")
		}
		if record {
			if err := validateEventFields(f.Fields, depth+1, n); err != nil {
				return bad("%v", err)
			}
		}
		if len(f.Example) > 0 {
			if len(f.Example) > MaxEventExampleBytes {
				return bad("the example is larger than %d bytes", MaxEventExampleBytes)
			}
			v, err := decodeEventJSON(f.Example)
			if err != nil {
				return bad("the example is not JSON")
			}
			if err := checkEventValue(f, v, f.Path); err != nil {
				return bad("the example does not match: %v", err)
			}
		}
	}
	return nil
}

// compactEventExamples rewrites every example as a JSON encoder writes it, so
// a declaration matches its own echo (see ParseManifest).
func compactEventExamples(fs []EventField) error {
	for i := range fs {
		if len(fs[i].Example) > 0 {
			c, err := json.Marshal(fs[i].Example)
			if err != nil {
				return fmt.Errorf("invalid event field example")
			}
			fs[i].Example = c
		}
		if err := compactEventExamples(fs[i].Fields); err != nil {
			return err
		}
	}
	return nil
}

// EffectiveFields are the fields the host offers for an event: the declared
// ones, or, for a declaration without fields (before EventFeatureLevel), the ones its
// key, title and anchor name. Derived fields carry the path as their label.
func EffectiveFields(d EventDeclaration) []EventField {
	if len(d.Fields) > 0 {
		return d.Fields
	}
	var out []EventField
	seen := map[string]bool{}
	add := func(path, typ, items string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		out = append(out, EventField{Path: path, Type: typ, Items: items, Label: Localized{Text: path}})
	}
	add(d.Key, FieldText, "")
	add(d.Title, FieldText, "")
	if a := d.Anchor; a != nil {
		add(a.Time, FieldTime, "")
		add(a.Zone, FieldText, "")
		add(a.AllDay, FieldYesNo, "")
		add(a.Following, FieldList, FieldTime)
	}
	return out
}

// EventPayloadError is the refusal of a payload that does not match its
// declaration. Its text names the path and says what is wrong; it never
// repeats the value.
type EventPayloadError struct {
	Path   string
	Reason string
}

func (e *EventPayloadError) Error() string {
	if e.Path == "" {
		return "the payload " + e.Reason
	}
	return "field " + e.Path + ": " + e.Reason
}

// ValidateEventPayload checks a payload against its declaration: it must be a
// JSON object, within MaxEventPayload, with the key the lifecycle needs, and
// every declared field that is present and not null must have its declared
// type. Undeclared paths pass. A declaration without fields checks the key
// only, as the host did before typed fields.
func ValidateEventPayload(d EventDeclaration, payload []byte) error {
	if len(payload) > MaxEventPayload {
		return &EventPayloadError{Reason: fmt.Sprintf("is larger than %d bytes", MaxEventPayload)}
	}
	doc, err := decodeEventJSON(payload)
	if err != nil {
		return &EventPayloadError{Reason: "is not JSON"}
	}
	if _, ok := doc.(map[string]any); !ok {
		return &EventPayloadError{Reason: "must be a JSON object"}
	}
	if d.Key != "" {
		v, ok := lookupEventPath(doc, d.Key)
		if (!ok || !scalarID(v)) && d.Lifecycle != EventOccurred {
			return &EventPayloadError{Path: d.Key, Reason: "the key is missing or empty"}
		}
	}
	return checkEventFields(d.Fields, doc, "")
}

// scalarID reports whether v can be the ID of a thing: non-empty text or a
// number.
func scalarID(v any) bool {
	switch x := v.(type) {
	case string:
		return x != ""
	case json.Number:
		return true
	}
	return false
}

func checkEventFields(fs []EventField, doc any, prefix string) error {
	for _, f := range fs {
		v, ok := lookupEventPath(doc, f.Path)
		if !ok || v == nil {
			continue
		}
		if err := checkEventValue(f, v, prefix+f.Path); err != nil {
			return err
		}
	}
	return nil
}

// checkEventValue checks one present value against its field.
func checkEventValue(f EventField, v any, path string) error {
	if f.Type == FieldList {
		list, ok := v.([]any)
		if !ok {
			return &EventPayloadError{Path: path, Reason: "want a list, got " + jsonKind(v)}
		}
		item := EventField{Type: f.Items, Fields: f.Fields}
		for i, x := range list {
			if x == nil {
				continue
			}
			if err := checkEventValue(item, x, path+"."+strconv.Itoa(i)); err != nil {
				return err
			}
		}
		return nil
	}
	want := f.Type
	ok := false
	switch want {
	case FieldText:
		_, ok = v.(string)
	case FieldNumber:
		_, ok = v.(json.Number)
	case FieldYesNo:
		_, ok = v.(bool)
	case FieldTime:
		s, isText := v.(string)
		if isText && !ValidEventTime(s) {
			return &EventPayloadError{Path: path, Reason: "want an RFC 3339 time or a date"}
		}
		ok = isText
	case FieldRecord:
		if _, ok = v.(map[string]any); ok {
			return checkEventFields(f.Fields, v, path+".")
		}
	}
	if !ok {
		return &EventPayloadError{Path: path, Reason: "want " + want + ", got " + jsonKind(v)}
	}
	return nil
}

// ValidEventTime reports whether s is a time a field of type time holds: RFC
// 3339, or a date alone (midnight UTC).
func ValidEventTime(s string) bool {
	if _, err := time.Parse(time.RFC3339, s); err == nil {
		return true
	}
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// jsonKind names the field type a decoded JSON value has.
func jsonKind(v any) string {
	switch v.(type) {
	case string:
		return FieldText
	case json.Number:
		return FieldNumber
	case bool:
		return FieldYesNo
	case []any:
		return FieldList
	case map[string]any:
		return FieldRecord
	case nil:
		return "null"
	}
	return "unknown"
}

// decodeEventJSON decodes one JSON value with numbers kept as text, so a large
// ID keeps its digits.
func decodeEventJSON(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("trailing data")
	}
	return v, nil
}

// lookupEventPath walks a dot path through objects, and through lists by a
// decimal index.
func lookupEventPath(doc any, path string) (any, bool) {
	cur := doc
	for seg := range strings.SplitSeq(path, ".") {
		switch x := cur.(type) {
		case map[string]any:
			v, ok := x[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			cur = x[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// SamplePayload builds a payload from the examples of the declared fields: the
// data a start shows, or tests with, before a real event arrives. A field
// without an example is left out; a record without one is built from its own
// fields.
func SamplePayload(d EventDeclaration) (json.RawMessage, error) {
	doc := map[string]any{}
	if err := sampleInto(doc, d.Fields); err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

func sampleInto(doc map[string]any, fs []EventField) error {
	for _, f := range fs {
		var v any
		switch {
		case len(f.Example) > 0:
			x, err := decodeEventJSON(f.Example)
			if err != nil {
				return fmt.Errorf("field %q: the example is not JSON", f.Path)
			}
			v = x
		case f.Type == FieldRecord:
			sub := map[string]any{}
			if err := sampleInto(sub, f.Fields); err != nil {
				return err
			}
			if len(sub) == 0 {
				continue
			}
			v = sub
		default:
			continue
		}
		setEventPath(doc, f.Path, v)
	}
	return nil
}

// setEventPath sets a dot path of objects, making the objects on the way.
// A segment that holds something else than an object is replaced.
func setEventPath(doc map[string]any, path string, v any) {
	segs := strings.Split(path, ".")
	cur := doc
	for _, s := range segs[:len(segs)-1] {
		next, ok := cur[s].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[s] = next
		}
		cur = next
	}
	cur[segs[len(segs)-1]] = v
}
