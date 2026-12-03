package fields

import (
	"fmt"
	"strings"
)

// Type is the type of a value that a start or a step gives.
type Type string

const (
	Text   Type = "text"
	Number Type = "number"
	YesNo  Type = "yesno"
	Time   Type = "time"
	List   Type = "list"
	Record Type = "record"
	// Any is the type of an input that takes a value of any type, and of a
	// path inside an output that declares no fields: its value is read as
	// its JSON kind says when the step runs. It is never declared by an
	// add-on.
	Any Type = "any"
)

// Valid tells whether t is one of the six types.
func (t Type) Valid() bool {
	switch t {
	case Text, Number, YesNo, Time, List, Record:
		return true
	}
	return false
}

// Field describes one value: a field of an event, an output of a step or an
// input it takes. It has the shape of the field declarations of add-on
// events, so one catalog can carry both.
type Field struct {
	// Path is a dot path. In a nested field (Fields of a record) it is
	// relative to the parent.
	Path string `json:"path"`
	Type Type   `json:"type"`
	// Items is the type of the elements of a list.
	Items Type `json:"items,omitempty"`
	// Label and Description map a language tag to text.
	Label       map[string]string `json:"label,omitempty"`
	Description map[string]string `json:"description,omitempty"`
	Example     any               `json:"example,omitempty"`
	// Fields are the fields of a record, or of the records of a list.
	Fields []Field `json:"fields,omitempty"`
}

// CheckFields reports the first error in a list of fields: an empty or
// repeated path, an unknown type, Items on a type that is not a list, or
// Fields on a type that holds no records.
func CheckFields(fs []Field) error { return checkFields(fs, false) }

// CheckPorts is CheckFields for the ports a kind gives, which may also be of
// type Any (with no fields): a person or an add-on never declares it.
func CheckPorts(fs []Field) error { return checkFields(fs, true) }

func checkFields(fs []Field, anyOK bool) error {
	seen := map[string]bool{}
	for _, f := range fs {
		if anyOK && f.Type == Any && len(f.Fields) == 0 && f.Items == "" {
			f.Type = Text // checked as a plain value
		}
		if err := checkField(f); err != nil {
			return err
		}
		if seen[f.Path] {
			return fmt.Errorf("field %q is declared twice", f.Path)
		}
		seen[f.Path] = true
	}
	return nil
}

// DotPath tells whether p is a dot path: names joined by dots, none empty.
func DotPath(p string) bool {
	return p != "" && !strings.HasPrefix(p, ".") && !strings.HasSuffix(p, ".") && !strings.Contains(p, "..")
}

func checkField(f Field) error {
	if !DotPath(f.Path) {
		return fmt.Errorf("field path %q is not a dot path", f.Path)
	}
	if !f.Type.Valid() {
		return fmt.Errorf("field %q has an unknown type %q", f.Path, f.Type)
	}
	if f.Items != "" && f.Type != List {
		return fmt.Errorf("field %q has items but is not a list", f.Path)
	}
	if f.Type == List && f.Items != "" && (!f.Items.Valid() || f.Items == List) {
		return fmt.Errorf("field %q has items of type %q", f.Path, f.Items)
	}
	holdsRecords := f.Type == Record || (f.Type == List && f.Items == Record)
	if len(f.Fields) > 0 && !holdsRecords {
		return fmt.Errorf("field %q has fields but holds no records", f.Path)
	}
	if err := CheckFields(f.Fields); err != nil {
		return fmt.Errorf("in field %q: %w", f.Path, err)
	}
	return nil
}

// Resolve finds the field that a path into a value of fs gives, as Lookup
// reads it when the step runs: a path through a list of records gives a
// list of what it names in each item, and a path inside a record or list
// that declares no fields gives Any (an add-on result whose shape is not
// declared). It is false for a path that the declared fields do not have.
func Resolve(fs []Field, path string) (Field, bool) {
	for _, f := range fs {
		if path == f.Path {
			return f, true
		}
		rest, ok := strings.CutPrefix(path, f.Path+".")
		if !ok {
			continue
		}
		holdsRecords := f.Type == Record || (f.Type == List && (f.Items == Record || f.Items == ""))
		if !holdsRecords && f.Type != Any {
			continue
		}
		if len(f.Fields) == 0 {
			return Field{Path: path, Type: Any}, true
		}
		sub, ok := Resolve(f.Fields, rest)
		if !ok {
			continue
		}
		sub.Path = path
		if f.Type == List && sub.Type != List {
			sub = Field{Path: path, Type: List, Items: sub.Type, Fields: sub.Fields}
			if sub.Items == Any {
				sub.Items = ""
			}
		}
		return sub, true
	}
	// Fields declared with dotted paths under one name (message.id,
	// message.from) are, together, the record of that name, as Lookup reads
	// it from the data.
	var inner []Field
	for _, f := range fs {
		if rest, ok := strings.CutPrefix(f.Path, path+"."); ok {
			f.Path = rest
			inner = append(inner, f)
		}
	}
	if len(inner) > 0 {
		return Field{Path: path, Type: Record, Fields: inner}, true
	}
	return Field{}, false
}

// Find returns the field that a dot path names, following the fields of a
// record. A path inside a list of records names a field of its items: for
// a list "to" of records with a field "address", "to.address" is that
// field, and its value is checked on each item.
func Find(fs []Field, path string) (Field, bool) {
	for _, f := range fs {
		if path == f.Path {
			return f, true
		}
		if rest, ok := strings.CutPrefix(path, f.Path+"."); ok && len(f.Fields) > 0 {
			if sub, ok := Find(f.Fields, rest); ok {
				return sub, true
			}
		}
	}
	return Field{}, false
}
