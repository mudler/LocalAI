// Package sse writes server-sent event streams from a channel, for the
// endpoints that push events to the browser.
package sse

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
)

type drainKey struct{}

// DrainOnShutdown gives subscriptions a server-local stop signal. Cancelling
// the base context itself would also interrupt in-flight inference requests.
func DrainOnShutdown(srv *http.Server) {
	done := make(chan struct{})
	srv.RegisterOnShutdown(sync.OnceFunc(func() { close(done) }))
	base := srv.BaseContext
	srv.BaseContext = func(l net.Listener) context.Context {
		ctx := context.Background()
		if base != nil {
			ctx = base(l)
		}
		return context.WithValue(ctx, drainKey{}, (<-chan struct{})(done))
	}
}

// Draining returns nil for handlers served without DrainOnShutdown.
func Draining(ctx context.Context) <-chan struct{} {
	done, _ := ctx.Value(drainKey{}).(<-chan struct{})
	return done
}

// Events writes the values of events as server-sent events until the client
// goes away or the channel closes. A closed channel means the subscriber fell
// behind; the client reconnects and reads what it missed. frame gives the event
// name and the value to encode. A value that cannot be encoded is skipped. A
// heartbeat comment, sent every `every`, keeps idle proxies from closing the
// stream.
func Events[T any](c echo.Context, events <-chan T, every time.Duration, frame func(T) (name string, data any)) error {
	return Stream(c, events, every, func(v T) (string, string, any) {
		name, data := frame(v)
		return "", name, data
	})
}

// Stream is Events with an event id on each event (none when id
// is empty), which a browser sends back as Last-Event-ID when it reconnects,
// and a heartbeat interval of the caller's choice.
func Stream[T any](c echo.Context, events <-chan T, every time.Duration, frame func(T) (id, name string, data any)) error {
	w := c.Response()
	w.Header().Set(echo.HeaderContentType, "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	w.Flush()

	ctx := c.Request().Context()
	drain := Draining(ctx)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-drain:
			return nil
		case <-ctx.Done():
			return nil
		case <-tick.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return nil
			}
			w.Flush()
		case v, ok := <-events:
			if !ok {
				return nil
			}
			id, name, data := frame(v)
			raw, err := json.Marshal(data)
			if err != nil {
				continue
			}
			head := ""
			if id != "" {
				head = "id: " + id + "\n"
			}
			if _, err := w.Write([]byte(head + "event: " + name + "\ndata: " + string(raw) + "\n\n")); err != nil {
				return nil
			}
			w.Flush()
		}
	}
}
