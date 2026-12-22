package p2pshare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// DialFunc opens a stream to a paired peer for one request on share (empty for
// the list of shares). bulk says that the
// stream carries file data, and so needs a direct path: the dialer returns
// ErrRelayed when only a relayed path with a limit reaches the peer. relayed
// says that the path is a relay, which the client reports as a warning.
type DialFunc func(ctx context.Context, peer, share string, bulk bool) (conn net.Conn, relayed bool, err error)

// Client pulls shares from paired peers, with a local cache.
type Client struct {
	dial  DialFunc
	cache *Cache
	// Chunk is the bytes asked for by one read; default 4 MiB.
	Chunk int64
}

// NewClient returns a client.
func NewClient(dial DialFunc, cache *Cache) *Client {
	return &Client{dial: dial, cache: cache, Chunk: 4 << 20}
}

// Cache returns the cache and the mounts.
func (c *Client) Cache() *Cache { return c.cache }

// Result carries what the cache semantics add to an answer.
type Result struct {
	// Stale says that the owner could not be reached and the data comes from
	// the cache.
	Stale bool `json:"stale,omitempty"`
	// Relayed says that the path to the owner is a relay: a bulk transfer
	// needs a direct connection.
	Relayed bool `json:"relayed,omitempty"`
}

// Listing is a folder of a remote share.
type Listing struct {
	Result
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated,omitempty"`
}

// do sends one request and returns the response header and the stream, which
// the caller closes.
func (c *Client) do(ctx context.Context, peer string, bulk bool, req Request) (Response, net.Conn, bool, error) {
	conn, relayed, err := c.dial(ctx, peer, req.Share, bulk)
	if err != nil {
		if errors.Is(err, ErrRelayed) {
			return Response{}, nil, true, err
		}
		if errors.Is(err, ErrRevoked) {
			return Response{}, nil, relayed, c.remoteError(peer, req.Share, Response{Code: CodeShareGone})
		}
		return Response{}, nil, relayed, fmt.Errorf("%w: %v", ErrOffline, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	closeConn := func() { stop(); _ = conn.Close() }
	_ = conn.SetDeadline(time.Now().Add(requestTimeout))
	if err := writeFrame(conn, req); err != nil {
		closeConn()
		return Response{}, nil, relayed, fmt.Errorf("%w: %v", ErrOffline, err)
	}
	var resp Response
	if err := readFrame(conn, maxResponse, &resp); err != nil {
		closeConn()
		if ctx.Err() != nil {
			return Response{}, nil, relayed, ctx.Err()
		}
		return Response{}, nil, relayed, fmt.Errorf("%w: %v", ErrOffline, err)
	}
	if !resp.OK {
		closeConn()
		return Response{}, nil, relayed, c.remoteError(peer, req.Share, resp)
	}
	return resp, closeStream{Conn: conn, stop: stop}, relayed, nil
}

type closeStream struct {
	net.Conn
	stop func() bool
}

func (s closeStream) Close() error { s.stop(); return s.Conn.Close() }

// remoteError maps an error of the owner. A share that is gone is a
// revocation: the mount and the cache go with it.
func (c *Client) remoteError(peer, share string, r Response) error {
	switch r.Code {
	case CodeShareGone:
		if share != "" {
			_ = c.cache.Unmount(peer, share)
			_ = c.cache.Purge(peer, share)
		}
		return ErrRevoked
	case CodeNotFound:
		return ErrNotFound
	default:
		return fmt.Errorf("%w: %s", ErrInvalid, r.Error)
	}
}

// Shares lists the shares that a peer offers.
func (c *Client) Shares(ctx context.Context, peer string) ([]Offered, error) {
	resp, conn, _, err := c.do(ctx, peer, false, Request{Op: OpShares})
	if err != nil {
		return nil, err
	}
	_ = conn.Close()
	return resp.Shares, nil
}

// List lists a folder of a share. When the owner cannot be reached, the last
// listing in the cache answers, marked Stale.
func (c *Client) List(ctx context.Context, peer, share, p string) (Listing, error) {
	if !validID(peer) || !validID(share) {
		return Listing{}, fmt.Errorf("%w: bad peer or share ID", ErrInvalid)
	}
	resp, conn, relayed, err := c.do(ctx, peer, false, Request{Op: OpList, Share: share, Path: p})
	if err != nil {
		if errors.Is(err, ErrOffline) {
			if l, ok := c.cache.getListing(peer, share, p); ok {
				return Listing{Result: Result{Stale: true}, Entries: l.Entries, Truncated: l.Truncated}, nil
			}
		}
		return Listing{}, err
	}
	_ = conn.Close()
	_ = c.cache.putListing(peer, share, p, listingFile{Entries: resp.Entries, Truncated: resp.Truncated, At: time.Now().UTC()})
	return Listing{Result: Result{Relayed: relayed}, Entries: resp.Entries, Truncated: resp.Truncated}, nil
}

// Fetched is a file in the cache.
type Fetched struct {
	Result
	// Path is the local file; it is complete.
	Path  string
	Entry Entry
}

// Fetch makes sure that the file is in the cache and returns it. A file that
// is cached and unchanged is not pulled again. A partial transfer resumes
// where it stopped, as long as the file did not change. When the owner
// cannot be reached, a cached copy answers, marked Stale.
func (c *Client) Fetch(ctx context.Context, peer, share, p string) (Fetched, error) {
	if !validID(peer) || !validID(share) {
		return Fetched{}, fmt.Errorf("%w: bad peer or share ID", ErrInvalid)
	}
	resp, conn, relayed, err := c.do(ctx, peer, false, Request{Op: OpStat, Share: share, Path: p})
	if err != nil {
		if errors.Is(err, ErrOffline) {
			if path, e, ok := c.cache.Cached(peer, share, p); ok {
				return Fetched{Result: Result{Stale: true}, Path: path, Entry: e}, nil
			}
		}
		return Fetched{}, err
	}
	_ = conn.Close()
	entry := *resp.Entry
	if entry.Kind != "file" {
		return Fetched{}, fmt.Errorf("%w: not a file", ErrInvalid)
	}
	res := Result{Relayed: relayed}
	data, part, meta, err := c.cache.blob(peer, share, p)
	if err != nil {
		return Fetched{}, err
	}
	if m, ok := readMeta(meta); ok && m.ETag == entry.ETag {
		if fi, err := os.Stat(data); err == nil && fi.Size() == m.Size {
			return Fetched{Result: res, Path: data, Entry: entry}, nil
		}
	}
	for attempt := 0; ; attempt++ {
		err = c.pull(ctx, peer, share, p, entry, data, part, meta)
		if !errors.Is(err, ErrChanged) || attempt > 0 {
			break
		}
		// The file changed under the transfer: start again from its new state.
		resp, conn, _, serr := c.do(ctx, peer, false, Request{Op: OpStat, Share: share, Path: p})
		if serr != nil {
			err = serr
			break
		}
		_ = conn.Close()
		entry = *resp.Entry
		_ = os.Remove(part)
	}
	if err != nil {
		if errors.Is(err, ErrOffline) {
			if path, e, ok := c.cache.Cached(peer, share, p); ok {
				return Fetched{Result: Result{Stale: true, Relayed: relayed}, Path: path, Entry: e}, nil
			}
		}
		return Fetched{}, err
	}
	return Fetched{Result: res, Path: data, Entry: entry}, nil
}

// pull downloads entry into part, resuming from what part holds, and moves
// it to data. part stays on a failure, so the next call resumes.
func (c *Client) pull(ctx context.Context, peer, share, p string, entry Entry, data, part, meta string) error {
	var have int64
	if m, ok := readMeta(part + ".meta"); ok && m.ETag == entry.ETag {
		if fi, err := os.Stat(part); err == nil && fi.Size() <= entry.Size {
			have = fi.Size()
		}
	}
	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := f.Truncate(have); err != nil {
		return err
	}
	if err := writeMeta(part+".meta", blobMeta{ETag: entry.ETag, Size: entry.Size}); err != nil {
		return err
	}
	chunk := c.Chunk
	if chunk <= 0 || chunk > MaxChunk {
		chunk = MaxChunk
	}
	for have < entry.Size {
		resp, conn, _, err := c.do(ctx, peer, true, Request{Op: OpRead, Share: share, Path: p, Offset: have, Length: chunk})
		if err != nil {
			return err
		}
		if resp.Entry == nil || resp.Entry.ETag != entry.ETag {
			_ = conn.Close()
			return ErrChanged
		}
		if resp.Length <= 0 || resp.Offset != have {
			_ = conn.Close()
			return fmt.Errorf("%w: unexpected chunk", ErrInvalid)
		}
		_ = conn.SetDeadline(time.Now().Add(chunkTimeout))
		n, err := io.Copy(io.NewOffsetWriter(f, have), io.LimitReader(conn, resp.Length))
		_ = conn.Close()
		have += n
		if err != nil || n != resp.Length {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%w: the transfer stopped", ErrOffline)
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := os.Rename(part, data); err != nil {
		return err
	}
	_ = os.Remove(part + ".meta")
	return writeMeta(meta, blobMeta{ETag: entry.ETag, Size: entry.Size})
}
