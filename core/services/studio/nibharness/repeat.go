package nibharness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"sync"
)

// A model that gets an answer it does not like (most often a search with no
// hit) tends to send the very same call again, and again, until the step limit
// ends the turn: 40 identical calls and minutes of generation for one answer.
// The guard below notices a call that repeats an earlier call of the same turn
// with the same tool, the same arguments and, so far, the same result. A call
// that may have changed something in between makes the earlier results stale: a
// test command that fails the same way twice can pass after the next edit.
const (
	// repeatRuns is how often an identical call runs while its result stays
	// the same. Two lets a model retry once after a passing failure.
	repeatRuns = 2
	// repeatNotes is how often the model is told it repeats itself before the
	// tool loop of the turn ends.
	repeatNotes = 1
)

// repeatNote is the tool result of a call the guard does not run.
func repeatNote(n int) string {
	return fmt.Sprintf("You already made this exact call %d times in this turn and got the same result each time. "+
		"Do not repeat it. Answer the user with what you have, or say that you could not find it.", n)
}

// repeatGuard remembers the tool calls of one turn. It is safe for concurrent
// use: a batch of calls can run in parallel.
type repeatGuard struct {
	mu    sync.Mutex
	calls map[string]*repeatedCall
	// stop is set when the model repeated a call after it was told not to.
	stop bool
}

type repeatedCall struct {
	result string
	// same counts the runs in a row that gave result; notes the calls answered
	// with repeatNote instead of a run.
	same, notes int
}

// reset forgets the calls of the last turn.
func (g *repeatGuard) reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls, g.stop = nil, false
}

// stopped reports whether the tool loop of this turn is to end.
func (g *repeatGuard) stopped() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stop
}

// repeatKey is the tool and its arguments as JSON with sorted keys, so that the
// order of the keys and the white space do not make two calls differ.
func repeatKey(name string, args json.RawMessage) string {
	canon := bytes.TrimSpace(args)
	var v any
	// UseNumber keeps large numbers (ids) exact, so two of them stay apart.
	dec := json.NewDecoder(bytes.NewReader(canon))
	dec.UseNumber()
	if len(canon) > 0 && dec.Decode(&v) == nil {
		if b, err := json.Marshal(v); err == nil {
			canon = b
		}
	}
	if len(canon) == 0 || bytes.Equal(canon, []byte("null")) {
		canon = []byte("{}")
	}
	return name + "\x00" + string(canon)
}

// before is asked before a call runs. It returns the note to give the model
// in place of a run, or "" to run the call.
func (g *repeatGuard) before(key string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.calls[key]
	if c == nil || c.same < repeatRuns {
		return ""
	}
	made := c.same + c.notes
	if c.notes >= repeatNotes {
		g.stop = true
	}
	c.notes++
	return repeatNote(made)
}

// after records the result of a call that ran; an error counts with its text.
// Unless the tool only reads, the other calls are forgotten: they may give
// another result now. The call itself stays, so a model that repeats one
// changing call is still stopped.
func (g *repeatGuard) after(key, result string, readOnly bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !readOnly {
		maps.DeleteFunc(g.calls, func(k string, _ *repeatedCall) bool { return k != key })
	}
	if g.calls == nil {
		g.calls = map[string]*repeatedCall{}
	}
	c := g.calls[key]
	switch {
	case c == nil:
		g.calls[key] = &repeatedCall{result: result, same: 1}
	case c.result == result:
		c.same++
	default:
		// A call whose result changes (a job that makes progress) is not a
		// loop: count again from this result.
		c.result, c.same, c.notes = result, 1, 0
	}
}
