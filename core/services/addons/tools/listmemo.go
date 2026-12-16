package tools

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/buildtrace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// One build of the tools of a chat asks for the apps list many times: for the
// tools, their titles, the skills, the context files, the providers, the tools
// that replace built-in ones. Each is a request to the add-on owner, which on a
// frontend crosses the cluster. A build therefore asks once per actor and
// reads that answer again.
//
// The answer lives only as long as the build: nothing is kept between builds,
// so there is nothing to invalidate. A tool call never reads it (see
// liveListing): the access of the actor is checked by the owner at every call.

type listMemoKey struct{}

type listMemo struct {
	closed atomic.Bool
	mu     sync.Mutex
	lists  map[contract.Actor]*memoList
}

type memoList struct {
	done chan struct{}
	list apps.List
	err  error
}

// WithListMemo returns a context in which the listings of the chats adapter
// share one apps list per actor, and the function that ends the sharing: after
// it, also a context that was kept asks the owner again. Inside a context that
// shares already it changes nothing.
func WithListMemo(ctx context.Context) (context.Context, func()) {
	if m, _ := ctx.Value(listMemoKey{}).(*listMemo); m != nil && !m.closed.Load() {
		return ctx, func() {}
	}
	m := &listMemo{lists: map[contract.Actor]*memoList{}}
	return context.WithValue(ctx, listMemoKey{}, m), func() { m.closed.Store(true) }
}

// liveListing is ctx without the shared list of a build, for a call.
func liveListing(ctx context.Context) context.Context {
	if ctx.Value(listMemoKey{}) == nil {
		return ctx
	}
	return context.WithValue(ctx, listMemoKey{}, (*listMemo)(nil))
}

// apps is the apps list of the actor. The caller must not change it: a build
// shares it.
func (t *ToolAdapter) apps(ctx context.Context, actor contract.Actor) (apps.List, error) {
	fetch := func() (apps.List, error) {
		defer buildtrace.Start(ctx, "addons:list")()
		return t.backend.Apps(ctx, actor)
	}
	m, _ := ctx.Value(listMemoKey{}).(*listMemo)
	// Only the chats adapter shares: it is the one a build of chat tools
	// reads, and another adapter may see the owner through another filter.
	if !t.actions || m == nil || m.closed.Load() {
		return fetch()
	}
	m.mu.Lock()
	e := m.lists[actor]
	if e == nil {
		e = &memoList{done: make(chan struct{})}
		m.lists[actor] = e
		m.mu.Unlock()
		defer close(e.done)
		e.list, e.err = fetch()
		// An owner that could not answer is asked once per build too, or each
		// reader would wait out its own timeout. A cancelled request says
		// nothing about the owner.
		if e.err != nil && ctx.Err() != nil {
			m.mu.Lock()
			delete(m.lists, actor)
			m.mu.Unlock()
		}
		return e.list, e.err
	}
	m.mu.Unlock()
	select {
	case <-e.done:
		return e.list, e.err
	case <-ctx.Done():
		return apps.List{}, ctx.Err()
	}
}
