package studio

import (
	"context"
	"sync"
)

// kindsMemoKey keys the per-request memo of the kinds in a context.
type kindsMemoKey struct{}

// kindsMemo holds the answer of one Transport.Kinds call for the life of one
// request.
type kindsMemo struct {
	once  sync.Once
	kinds []ConnectorKind
	err   error
}

// withKindsMemo returns a context in which the first kinds call asks the
// transport and every later call gets the same answer. Use it around work that
// reads the kinds once per binding: on a node that does not run the add-ons,
// each call is a round trip to the node that does. The memo ends with the
// context, so a request never sees a kind list older than itself.
func withKindsMemo(ctx context.Context) context.Context {
	if _, ok := ctx.Value(kindsMemoKey{}).(*kindsMemo); ok {
		return ctx
	}
	return context.WithValue(ctx, kindsMemoKey{}, &kindsMemo{})
}

// kinds lists the kinds that running add-ons serve now. Without a memo in ctx
// it asks the transport every time.
func (c *Connectors) kinds(ctx context.Context) ([]ConnectorKind, error) {
	m, ok := ctx.Value(kindsMemoKey{}).(*kindsMemo)
	if !ok {
		return c.o.Transport.Kinds(ctx)
	}
	m.once.Do(func() { m.kinds, m.err = c.o.Transport.Kinds(ctx) })
	return m.kinds, m.err
}
