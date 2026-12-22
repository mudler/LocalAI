package p2psharing

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"
)

// DialFunc opens a stream of Protocol to a paired peer. bulk asks for a path
// without a data limit.
type DialFunc func(ctx context.Context, peer string, bulk bool) (net.Conn, error)

// Client asks the peers what they share and opens their shares.
type Client struct {
	Dial DialFunc
}

// RemoteError is a refusal of the peer.
type RemoteError struct {
	Status  int
	Message string
}

func (e *RemoteError) Error() string {
	return fmt.Sprintf("p2psharing: the peer answered %d: %s", e.Status, e.Message)
}

const catalogTimeout = 8 * time.Second

// Catalog asks a peer for the shares it offers to this instance.
func (c *Client) Catalog(ctx context.Context, peer string) ([]CatalogEntry, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	conn, err := c.Dial(ctx, peer, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	h, _, err := roundTrip(conn, Request{V: Version, Op: OpCatalog})
	if err != nil {
		return nil, err
	}
	return h.Catalog, nil
}

// Open starts one call on a share of a peer. On success the caller owns conn
// and speaks the kind's protocol on it; the header carries the call ID.
func (c *Client) Open(ctx context.Context, peer string, kind Kind, ref, call string, params any, bulk bool) (net.Conn, Header, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, Header{}, err
	}
	conn, err := c.Dial(ctx, peer, bulk)
	if err != nil {
		return nil, Header{}, err
	}
	if params == nil {
		raw = nil
	}
	h, r, err := roundTrip(conn, Request{V: Version, Op: OpOpen, Kind: kind, Ref: ref, Call: call, Params: raw})
	if err != nil {
		_ = conn.Close()
		return nil, h, err
	}
	return &bufConn{Conn: conn, r: r}, h, nil
}

// Cancel ends a call of this instance on a peer from another stream.
func (c *Client) Cancel(ctx context.Context, peer, call string) error {
	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	conn, err := c.Dial(ctx, peer, false)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	_, _, err = roundTrip(conn, Request{V: Version, Op: OpCancel, ID: call})
	return err
}

func roundTrip(conn net.Conn, req Request) (Header, *bufio.Reader, error) {
	line, _ := json.Marshal(req)
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return Header{}, nil, err
	}
	r := bufio.NewReader(conn)
	raw, err := readLine(r, maxRequest)
	if err != nil {
		return Header{}, nil, fmt.Errorf("p2psharing: reading the answer: %w", err)
	}
	var h Header
	if err := json.Unmarshal(raw, &h); err != nil {
		return Header{}, nil, fmt.Errorf("p2psharing: bad answer: %w", err)
	}
	if h.Status != http.StatusOK {
		return h, nil, &RemoteError{Status: h.Status, Message: h.Error}
	}
	return h, r, nil
}
