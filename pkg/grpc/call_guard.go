package grpc

import (
	"context"
	"sync"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"google.golang.org/grpc"
)

// CallGuard runs before a call that can carry content of a request reaches the
// backend. The client calls the function that it returns once, when the call,
// or its whole stream, ended.
type CallGuard func(ctx context.Context) (release func())

// contentFree are the calls that carry nothing of a request: lifecycle,
// progress and metrics. A CallGuard does not run for them.
//
// Every other call is guarded, also one that this list does not know yet. So a
// new method of the backend service needs no change here, and must be added
// only when it can never carry content.
var contentFree = map[string]bool{
	pb.Backend_Health_FullMethodName:        true,
	pb.Backend_Free_FullMethodName:          true,
	pb.Backend_LoadModel_FullMethodName:     true,
	pb.Backend_LoadProgress_FullMethodName:  true,
	pb.Backend_Status_FullMethodName:        true,
	pb.Backend_GetMetrics_FullMethodName:    true,
	pb.Backend_ModelMetadata_FullMethodName: true,
}

// GuardCalls sets the guard of the client under b, looking through its
// decorators. It returns false when b has no client with a connection, such as
// a backend that runs in this process.
func GuardCalls(b Backend, guard CallGuard) bool {
	for range maxBackendUnwrapDepth {
		if c, ok := b.(*Client); ok {
			c.guard.Store(&guard)
			return true
		}
		wrapper, ok := b.(BackendUnwrapper)
		if !ok {
			return false
		}
		b = wrapper.Unwrap()
	}
	return false
}

// guardOf returns the release of a call. It is never nil.
func (c *Client) guardOf(ctx context.Context, method string) func() {
	guard := c.guard.Load()
	if guard == nil || *guard == nil || contentFree[method] {
		return func() {}
	}
	return sync.OnceFunc((*guard)(ctx))
}

// guardUnary and guardStream sit on the connection, below every method of the
// client, so that no method can go around the guard.
func (c *Client) guardUnary(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	defer c.guardOf(ctx, method)()
	return invoke(ctx, method, req, reply, cc, opts...)
}

func (c *Client) guardStream(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, open grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	release := c.guardOf(ctx, method)
	stream, err := open(ctx, desc, cc, method, append(opts[:len(opts):len(opts)], grpc.OnFinish(func(error) { release() }))...)
	if err != nil {
		release()
	}
	return stream, err
}
