package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// values holds, in the memory of this process, the content of the runs
// that keep none in the store: the received data, the inputs and outputs
// of their steps. It is per process by design (see the package doc).
type values struct {
	mu   sync.Mutex
	runs map[string]*runValues
}

type runValues struct {
	event node.Values
	// in and out by step and item (workflows.StepRecord for the step).
	in    map[stepItem]node.Values
	out   map[stepItem]node.Values
	given map[stepItem]node.Values
}

type stepItem struct {
	step string
	item int
}

func newValues() *values { return &values{runs: map[string]*runValues{}} }

func (v *values) run(id string) *runValues {
	r := v.runs[id]
	if r == nil {
		r = &runValues{in: map[stepItem]node.Values{}, out: map[stepItem]node.Values{}, given: map[stepItem]node.Values{}}
		v.runs[id] = r
	}
	return r
}

func (v *values) setEvent(runID string, ev node.Values) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.run(runID).event = ev
}

func (v *values) getEvent(runID string) (node.Values, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r := v.runs[runID]
	if r == nil || r.event == nil {
		return nil, false
	}
	return r.event, true
}

func (v *values) set(runID, step string, item int, in, out node.Values) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r := v.run(runID)
	if in != nil {
		r.in[stepItem{step, item}] = in
	}
	if out != nil {
		r.out[stepItem{step, item}] = out
	}
}

func (v *values) get(runID, step string, item int, output bool) (node.Values, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r := v.runs[runID]
	if r == nil {
		return nil, false
	}
	m := r.in
	if output {
		m = r.out
	}
	got, ok := m[stepItem{step, item}]
	return got, ok
}

func (v *values) setGiven(runID, step string, item int, out node.Values) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.run(runID).given[stepItem{step, item}] = out
}

func (v *values) getGiven(runID, step string, item int) (node.Values, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r := v.runs[runID]
	if r == nil {
		return nil, false
	}
	out, ok := r.given[stepItem{step, item}]
	return out, ok
}

func (v *values) drop(runID string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.runs, runID)
}

// decodeValues reads a stored JSON object; numbers stay json.Number, as in
// received data.
func decodeValues(raw json.RawMessage) (node.Values, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	doc, err := fields.Decode(raw)
	if err != nil {
		return nil, false
	}
	m, ok := doc.(map[string]any)
	if !ok {
		return nil, false
	}
	return node.Values(m), true
}

func encodeValues(v node.Values) json.RawMessage {
	if v == nil {
		v = node.Values{}
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

// pick reads the value of an out field by its path: an output by name, or
// a field inside one ("message.subject" in the output "message").
func pick(out node.Values, path string) (any, bool) {
	if v, ok := out[path]; ok {
		return v, true
	}
	for k, v := range out {
		rest, ok := strings.CutPrefix(path, k+".")
		if !ok {
			continue
		}
		if got, _, found := fields.Lookup(v, rest); found {
			return got, true
		}
	}
	// Outputs under one name (message.id, message.from) are, together, the
	// record of that name.
	rec := map[string]any{}
	for k, v := range out {
		if rest, ok := strings.CutPrefix(k, path+"."); ok {
			put(rec, strings.Split(rest, "."), v)
		}
	}
	if len(rec) > 0 {
		return rec, true
	}
	return nil, false
}

// put sets v at the path segs inside m, making the records on the way.
func put(m map[string]any, segs []string, v any) {
	for _, seg := range segs[:len(segs)-1] {
		next, ok := m[seg].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[seg] = next
		}
		m = next
	}
	m[segs[len(segs)-1]] = v
}

// checkBudget fails outputs with a value over ValueBudget and returns the
// size of all of them.
func checkBudget(out node.Values) (int, error) {
	total := 0
	for k, v := range out {
		raw, err := json.Marshal(v)
		if err != nil {
			return 0, fmt.Errorf("the output %q cannot be written as JSON: %w", k, err)
		}
		if len(raw) > ValueBudget {
			return 0, fmt.Errorf("the output %q is larger than %d KiB", k, ValueBudget>>10)
		}
		total += len(raw)
	}
	return total, nil
}

func copyValues(in node.Values) node.Values {
	out := make(node.Values, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
