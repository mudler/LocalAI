package p2pagent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// ResponseWriter is where a Runner writes the answer. WriteHeader may be
// called once, before the first Write; a Write without it answers 200.
type ResponseWriter interface {
	io.Writer
	WriteHeader(status int)
	// Fail answers with a status and a message, instead of a body. It does
	// nothing once the answer started.
	Fail(status int, msg string)
}

// Runner runs one chat of a shared agent on this instance. body is the chat
// completion request of the caller. It must stop when ctx ends: a revoked
// share cancels it.
type Runner func(ctx context.Context, s Share, body []byte, w ResponseWriter) error

// Server answers the streams of ProtoAgentChat.
type Server struct {
	Store  Store
	Runner Runner
	// Paired says whether the peer is a paired peer now. It is the pairing
	// gate: the host already refuses an unpaired peer, and this check is made
	// again for each request, so a peer revoked in the meantime is refused.
	Paired func(peer string) bool
	// Allow decides whether a peer may use a share; nil reads Share.Allows.
	// The sharing center sets it, so one rule decides for both streams.
	Allow func(peer string, s Share) bool

	mu     sync.Mutex
	active map[*call]struct{}
}

type call struct {
	share  string
	peer   string
	cancel context.CancelFunc
}

// ServeConn serves the one request of conn, the stream of peer, and closes it.
func (s *Server) ServeConn(ctx context.Context, conn net.Conn, peer string) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	r := bufio.NewReader(conn)
	w := &answer{conn: conn}
	line, err := readLine(r, MaxRequestBytes)
	if err != nil {
		w.fail(http.StatusBadRequest, "bad request")
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var req Request
	if err := json.Unmarshal(line, &req); err != nil || req.V != Version {
		w.fail(http.StatusBadRequest, "bad request")
		return
	}
	if s.Paired == nil || !s.Paired(peer) {
		w.fail(http.StatusForbidden, "this peer is not paired")
		return
	}
	switch req.Op {
	case OpList:
		s.list(ctx, w, peer)
	case OpChat:
		s.chat(ctx, w, conn, peer, req)
	default:
		w.fail(http.StatusBadRequest, "unknown operation")
	}
}

func (s *Server) list(ctx context.Context, w *answer, peer string) {
	all, err := s.Store.List(ctx)
	if err != nil {
		w.fail(http.StatusInternalServerError, "could not list the agents")
		return
	}
	infos := []Info{}
	for _, sh := range all {
		if s.allows(peer, sh) {
			infos = append(infos, Info{ID: sh.ID, Name: sh.Name, Description: sh.Description})
		}
	}
	w.header(Header{Status: http.StatusOK, Shares: infos})
}

func (s *Server) chat(ctx context.Context, w *answer, conn net.Conn, peer string, req Request) {
	sh, err := s.Store.Get(ctx, req.Share)
	// A share the peer may not use looks like one that does not exist.
	if err != nil || !s.allows(peer, sh) {
		w.fail(http.StatusNotFound, "no such shared agent")
		return
	}
	if s.Runner == nil || len(req.Body) == 0 {
		w.fail(http.StatusBadRequest, "no chat request")
		return
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := &call{share: sh.ID, peer: peer, cancel: cancel}
	s.mu.Lock()
	if s.active == nil {
		s.active = map[*call]struct{}{}
	}
	s.active[c] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.active, c)
		s.mu.Unlock()
	}()
	// The share may have been removed between the lookup and the registration
	// of the call: look again, now that Revoke can reach the call.
	if cur, err := s.Store.Get(ctx, sh.ID); err != nil || !s.allows(peer, cur) {
		w.fail(http.StatusNotFound, "no such shared agent")
		return
	}
	// A revoked chat ends at once, also when it is blocked writing to a slow
	// peer.
	stop := context.AfterFunc(cctx, func() { _ = conn.Close() })
	defer stop()
	// The caller sends nothing more: a close on its side ends the chat.
	go func() {
		_, _ = io.Copy(io.Discard, conn)
		cancel()
	}()
	if err := s.Runner(cctx, sh, req.Body, w); err != nil && !w.started() {
		if errors.Is(err, context.Canceled) {
			w.fail(http.StatusNotFound, "no such shared agent")
			return
		}
		xlog.Warn("P2P: shared agent chat failed", "share", sh.ID, "error", err)
		w.fail(http.StatusBadGateway, "the agent could not answer")
	}
}

// Revoke stops the chats running on a share, at once. Call it after the share
// is deleted or narrowed.
func (s *Server) Revoke(share string) {
	s.revoke(func(c *call) bool { return c.share == share })
}

// RevokePeer stops the chats of a peer, for a peer that is not paired any
// more.
func (s *Server) RevokePeer(peer string) {
	s.revoke(func(c *call) bool { return c.peer == peer })
}

// Recheck stops the chats whose share is gone or does not allow its peer
// now, and those of peers that are not paired.
func (s *Server) Recheck(ctx context.Context) {
	s.revoke(func(c *call) bool {
		if s.Paired == nil || !s.Paired(c.peer) {
			return true
		}
		sh, err := s.Store.Get(ctx, c.share)
		return err != nil || !s.allows(c.peer, sh)
	})
}

func (s *Server) revoke(match func(*call) bool) {
	s.mu.Lock()
	var hit []*call
	for c := range s.active {
		if match(c) {
			hit = append(hit, c)
		}
	}
	s.mu.Unlock()
	for _, c := range hit {
		c.cancel()
	}
}

// answer writes the header line and the body to the stream.
type answer struct {
	mu   sync.Mutex
	conn net.Conn
	sent bool
}

func (a *answer) started() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sent
}

func (a *answer) header(h Header) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.headerLocked(h)
}

func (a *answer) headerLocked(h Header) {
	if a.sent {
		return
	}
	a.sent = true
	line, _ := json.Marshal(h)
	_, _ = a.conn.Write(append(line, '\n'))
}

func (a *answer) fail(status int, msg string) {
	a.header(Header{Status: status, Error: msg})
}

func (a *answer) Fail(status int, msg string) { a.fail(status, msg) }

func (a *answer) WriteHeader(status int) { a.header(Header{Status: status}) }

func (a *answer) Write(p []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.headerLocked(Header{Status: http.StatusOK})
	return a.conn.Write(p)
}

func (s *Server) allows(peer string, sh Share) bool {
	if s.Allow != nil {
		return s.Allow(peer, sh)
	}
	return sh.Allows(peer)
}
