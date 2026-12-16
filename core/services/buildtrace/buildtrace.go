// Package buildtrace times the sources that one build of a chat's tools asks:
// the add-on owner, each add-on called on the way, each MCP server. The code
// that reaches a source records it on the context; without a trace on the
// context, recording costs nothing.
package buildtrace

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

type key struct{}

type entry struct {
	calls int
	total time.Duration
}

// Trace collects the times of one build. It is safe for concurrent use.
type Trace struct {
	mu sync.Mutex
	m  map[string]entry
}

// With returns a context that records into a new trace.
func With(ctx context.Context) (context.Context, *Trace) {
	t := &Trace{m: map[string]entry{}}
	return context.WithValue(ctx, key{}, t), t
}

// Start times one request to source until the returned function is called.
func Start(ctx context.Context, source string) func() {
	t, _ := ctx.Value(key{}).(*Trace)
	if t == nil {
		return func() {}
	}
	begin := time.Now()
	return func() {
		d := time.Since(begin)
		t.mu.Lock()
		defer t.mu.Unlock()
		e := t.m[source]
		t.m[source] = entry{calls: e.calls + 1, total: e.total + d}
	}
}

// String lists the sources, the slowest first, as "name=12ms" and, for a
// source asked more than once, "name=30msx3". Sources run side by side, so the
// times do not add up to the time of the build. A source that has not answered
// yet is not listed.
func (t *Trace) String() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	names := make([]string, 0, len(t.m))
	for n := range t.m {
		names = append(names, n)
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(t.m[b].total, t.m[a].total), strings.Compare(a, b))
	})
	parts := make([]string, len(names))
	for i, n := range names {
		e := t.m[n]
		parts[i] = fmt.Sprintf("%s=%dms", n, e.total.Milliseconds())
		if e.calls > 1 {
			parts[i] += fmt.Sprintf("x%d", e.calls)
		}
	}
	return strings.Join(parts, " ")
}
