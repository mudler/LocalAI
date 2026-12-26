package studio

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/mudler/nib/watch"

	"github.com/mudler/LocalAI/core/services/studio/loops"
)

// The condition until=all: every selected item of a list in the JSON output of
// the source has Field equal to one of Values. The whole list is read at each
// check, so progress counters and speeds that change between checks do not
// matter.

// reasonNotMet ends a wait whose condition can no longer be read as met: an
// item reached a value of wake_on, or an item that was there is gone. It is not
// a Satisfied reason.
const reasonNotMet = watch.Reason("condition_not_met")

const (
	// maxAllValues bounds the values that where, equals and wake_on list
	// together. They are stored with the wait.
	maxAllValues = 200
	// maxAllNamed bounds the items that a wake-up names.
	maxAllNamed = 10
)

// allCheck is what one check of an until=all wait found.
type allCheck struct {
	// woke are the selected items whose field has a value of wake_on; pending
	// those whose field is not in Values.
	woke, pending []string
	// gone are the values of where that were in the list and are not now;
	// missing are the values of where that are not in the list now.
	gone, missing []string
	// emptied says that items were selected before and none is now.
	emptied bool
}

// met reports whether the condition holds.
func (c allCheck) met(w *loops.Watch) bool {
	return w.Total > 0 && w.Matched == w.Total
}

func (c allCheck) stop() bool { return len(c.woke) > 0 || len(c.gone) > 0 || c.emptied }

// detail says why a stop happened.
func (c allCheck) detail(w *loops.Watch) string {
	var parts []string
	if len(c.woke) > 0 {
		parts = append(parts, "items that reached a value of wake_on: "+named(c.woke))
	}
	if len(c.gone) > 0 {
		parts = append(parts, "no longer in the list: "+named(c.gone))
	} else if c.emptied {
		parts = append(parts, "the items that were in the list are gone")
	}
	parts = append(parts, fmt.Sprintf("%d of %d matched", w.Matched, w.Total))
	return strings.Join(parts, "; ")
}

// summary says how far a wait that ran out had come.
func (c allCheck) summary(w *loops.Watch) string {
	parts := []string{fmt.Sprintf("%d of %d matched", w.Matched, w.Total)}
	if len(c.pending) > 0 {
		parts = append(parts, "not matching: "+named(c.pending))
	}
	if len(c.missing) > 0 {
		parts = append(parts, "not in the list: "+named(c.missing))
	}
	return strings.Join(parts, "; ")
}

func named(s []string) string {
	if len(s) <= maxAllNamed {
		return strings.Join(s, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(s[:maxAllNamed], ", "), len(s)-maxAllNamed)
}

// checkAll reads the list of an until=all wait and updates its counts and what
// it has seen. It returns a fieldAbsentError when the list has never been
// there, and another error when the output cannot be judged.
func checkAll(w *loops.Watch, text string) (allCheck, error) {
	var c allCheck
	v, err := decodeJSON(text)
	if err != nil {
		return c, err
	}
	if w.Items != "" {
		if v, err = walkJSON(v, w.Items); err != nil {
			var absent *fieldAbsentError
			if errors.As(err, &absent) && w.ListSeen {
				// Not a fieldAbsentError any more: the source changed shape.
				return c, errors.New(err.Error())
			}
			return c, err
		}
	}
	list, ok := v.([]any)
	if !ok && (v != nil || w.Items == "") {
		if w.Items == "" {
			return c, errors.New("the output is not a list: name the field that holds it in items")
		}
		return c, fmt.Errorf("the field %q of the output is not a list", w.Items)
	}
	w.ListSeen = true

	keys := make([]string, 0, len(w.Where))
	for k := range w.Where {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	present := map[string]bool{}
	selected, matched := 0, 0
	for i, item := range list {
		have := make([]string, 0, len(keys))
		for _, k := range keys {
			s, err := itemField(item, k)
			if err != nil || !slices.Contains(w.Where[k], s) {
				break
			}
			have = append(have, k+"="+s)
		}
		if len(have) != len(keys) {
			continue
		}
		selected++
		for _, h := range have {
			present[h] = true
		}
		label := itemLabel(item, i, have)
		s, err := itemField(item, w.Field)
		if err != nil {
			c.pending = append(c.pending, label)
			continue
		}
		w.FieldSeen = true
		label += fmt.Sprintf(" (%s=%s)", w.Field, watch.Cap(s, 80))
		switch {
		case slices.Contains(w.Values, s):
			matched++
		case slices.Contains(w.WakeOn, s):
			c.woke = append(c.woke, label)
		default:
			c.pending = append(c.pending, label)
		}
	}

	// A value of where that matches no item is something that is not done: it
	// counts in the total.
	missing := 0
	for _, k := range keys {
		n := 0
		for _, val := range w.Where[k] {
			if h := k + "=" + val; !present[h] {
				c.missing = append(c.missing, h)
				n++
			}
		}
		missing = max(missing, n)
	}
	for _, h := range w.Seen {
		if !present[h] {
			c.gone = append(c.gone, h)
		}
	}
	for h := range present {
		if !slices.Contains(w.Seen, h) {
			w.Seen = append(w.Seen, h)
		}
	}
	sort.Strings(w.Seen)
	c.emptied = selected == 0 && w.Selected
	w.Selected = w.Selected || selected > 0
	w.Matched, w.Total = matched, selected+missing
	return c, nil
}

func itemField(item any, path string) (string, error) {
	v, err := walkJSON(item, path)
	if err != nil {
		return "", err
	}
	return jsonText(v), nil
}

// itemLabel names an item for the wake-up: by the fields of where, else by its
// id, name or title, else by its position.
func itemLabel(item any, i int, have []string) string {
	if len(have) > 0 {
		return watch.Cap(strings.Join(have, " "), 120)
	}
	for _, k := range []string{"id", "name", "title"} {
		if s, err := itemField(item, k); err == nil && s != "" {
			return k + "=" + watch.Cap(s, 80)
		}
	}
	return "item " + strconv.Itoa(i)
}

// scalarText reads a value that a wait compares with: a string as it is, a
// number or a boolean as written.
func scalarText(raw json.RawMessage) (string, error) {
	var s string
	if len(raw) > 0 && raw[0] == '"' {
		err := json.Unmarshal(raw, &s)
		return s, err
	}
	t := strings.TrimSpace(string(raw))
	if t == "" || t[0] == '{' || t[0] == '[' {
		return "", fmt.Errorf("%q is not a single value", t)
	}
	return t, nil
}

// valueList reads a value or a list of values, sorted and without repeats.
func valueList(raw json.RawMessage) ([]string, error) {
	if emptyRaw(raw) {
		return nil, nil
	}
	items := []json.RawMessage{raw}
	if t := strings.TrimSpace(string(raw)); t[0] == '[' {
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
	}
	var out []string
	for _, it := range items {
		s, err := scalarText(it)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	sort.Strings(out)
	return slices.Compact(out), nil
}

// emptyRaw reports whether an optional argument was left empty.
func emptyRaw(raw json.RawMessage) bool {
	switch strings.TrimSpace(string(raw)) {
	case "", "null", `""`, "[]", "{}":
		return true
	}
	return false
}

// armAll checks the arguments of until=all and sets them on w.
func armAll(w *loops.Watch, items string, where map[string]json.RawMessage, equals, wakeOn json.RawMessage) error {
	if w.Field == "" || emptyRaw(equals) {
		return errors.New("all needs field and equals")
	}
	var err error
	w.Items = strings.TrimSpace(items)
	if w.Values, err = valueList(equals); err != nil {
		return fmt.Errorf("equals must be a value or a list of values: %w", err)
	}
	if w.WakeOn, err = valueList(wakeOn); err != nil {
		return fmt.Errorf("wake_on must be a value or a list of values: %w", err)
	}
	for _, v := range w.WakeOn {
		if slices.Contains(w.Values, v) {
			return fmt.Errorf("%q is in equals and in wake_on: it can be only one of them", v)
		}
	}
	n := len(w.Values) + len(w.WakeOn)
	for k, raw := range where {
		vals, err := valueList(raw)
		if err != nil || len(vals) == 0 || k == "" {
			return fmt.Errorf("where must map each item field to a value or a list of values, not %q", k)
		}
		if w.Where == nil {
			w.Where = map[string][]string{}
		}
		w.Where[k] = vals
		n += len(vals)
	}
	if n > maxAllValues {
		return fmt.Errorf("where, equals and wake_on list %d values, at most %d", n, maxAllValues)
	}
	return nil
}
