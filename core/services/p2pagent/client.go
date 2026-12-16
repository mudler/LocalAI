package p2pagent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
)

// Dialer opens a stream on ProtoAgentChat to a peer.
type Dialer func(ctx context.Context, peer string) (net.Conn, error)

// StatusError is a refusal of the owner.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("the owner answered %d", e.Status)
}

// ChatStatus is the HTTP status the owner answered.
func (e *StatusError) ChatStatus() int { return e.Status }

func open(ctx context.Context, dial Dialer, peer string, req Request) (net.Conn, *bufio.Reader, Header, error) {
	conn, err := dial(ctx, peer)
	if err != nil {
		return nil, nil, Header{}, err
	}
	// The stream ends when the context does.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	fail := func(err error) (net.Conn, *bufio.Reader, Header, error) {
		stop()
		_ = conn.Close()
		return nil, nil, Header{}, err
	}
	req.V = Version
	line, err := json.Marshal(req)
	if err != nil {
		return fail(err)
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return fail(err)
	}
	r := bufio.NewReader(conn)
	h, err := readHeader(r)
	if err != nil {
		return fail(err)
	}
	if h.Status != 200 {
		return fail(&StatusError{Status: h.Status, Message: h.Error})
	}
	return &stopConn{Conn: conn, stop: stop}, r, h, nil
}

type stopConn struct {
	net.Conn
	stop func() bool
}

func (c *stopConn) Close() error { c.stop(); return c.Conn.Close() }

// List returns the agents peer shares with this instance.
func List(ctx context.Context, dial Dialer, peer string) ([]Info, error) {
	conn, _, h, err := open(ctx, dial, peer, Request{Op: OpList})
	if err != nil {
		return nil, err
	}
	_ = conn.Close()
	return h.Shares, nil
}

// Chat sends a chat completion request to a shared agent of peer. The caller
// reads the streamed answer from the returned body and closes it; closing it
// ends the chat on the owner.
func Chat(ctx context.Context, dial Dialer, peer, share string, body []byte) (io.ReadCloser, error) {
	conn, r, _, err := open(ctx, dial, peer, Request{Op: OpChat, Share: share, Body: body})
	if err != nil {
		return nil, err
	}
	return &chatBody{r: r, c: conn}, nil
}

type chatBody struct {
	r *bufio.Reader
	c net.Conn
}

func (b *chatBody) Read(p []byte) (int, error) { return b.r.Read(p) }
func (b *chatBody) Close() error               { return b.c.Close() }
