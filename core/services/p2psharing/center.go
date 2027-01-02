package p2psharing

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/mudler/xlog"
)

// Directory is what the Center needs to know about the pairing and the
// sharing groups. A nil function means "no": nothing is paired, no group has
// the peer.
type Directory struct {
	// Paired says whether peer is a paired, active peer. Pairing is the
	// root of trust: it is read first, for every operation.
	Paired func(peer string) bool
	// InGroup says whether peer is a member of the sharing group.
	InGroup func(ctx context.Context, peer, group string) bool
	// Person returns the local account that owns the device peer, or "".
	Person func(peer string) string
	// Assigned says whether a sharing group that has the peer as a member
	// has the share assigned in the groups matrix.
	Assigned func(ctx context.Context, peer string, kind Kind, shareID string) bool
}

const (
	maxNameRunes   = 64
	maxAudience    = 200
	requestTimeout = 30 * time.Second
	maxRequest     = 1 << 20
)

// Center keeps the shares and serves them.
type Center struct {
	Registry *Registry
	Store    Store
	Dir      Directory
	Bus      *Bus
	Now      func() time.Time

	mu     sync.Mutex
	active map[*session]struct{}
	unsub  func()
}

type session struct {
	id     string
	share  string
	peer   string
	op     string
	cancel context.CancelFunc
}

// NewCenter returns a Center that listens to its own bus.
func NewCenter(store Store, reg *Registry, dir Directory) *Center {
	c := &Center{Registry: reg, Store: store, Dir: dir, Bus: &Bus{}, Now: time.Now, active: map[*session]struct{}{}}
	c.unsub = c.Bus.Subscribe(c.onEvent)
	return c
}

// Close stops listening to the bus and ends every open call.
func (c *Center) Close() {
	c.unsub()
	c.cancelWhere(func(*session) bool { return true })
}

// --- authorization ----------------------------------------------------------

// Authorize decides whether peer may run op on the share. It is the only
// place that decides: the catalog, an open and the recheck of a running call
// all use it. A nil error is a yes.
func (c *Center) Authorize(ctx context.Context, peer string, s Share, op string) error {
	if err := c.visible(ctx, peer, s); err != nil {
		return err
	}
	k, _ := c.Registry.Get(s.Kind)
	for _, o := range k.Describe(ctx, s).Ops {
		if o.Name == op {
			if !s.Access.Covers(o.Access) {
				return fmt.Errorf("%w: this share does not grant %s", ErrForbidden, o.Access)
			}
			return nil
		}
	}
	return fmt.Errorf("%w: unknown operation %q", ErrUnsupported, op)
}

// visible is Authorize without the operation: may peer see the share at all.
func (c *Center) visible(ctx context.Context, peer string, s Share) error {
	if c.Dir.Paired == nil || !c.Dir.Paired(peer) {
		return fmt.Errorf("%w: the peer is not paired", ErrForbidden)
	}
	if s.Direction != DirOut || s.State != StateActive {
		return ErrNotFound
	}
	k, ok := c.Registry.Get(s.Kind)
	if !ok || !k.Visible(ctx, s) {
		return ErrNotFound
	}
	if !c.inAudience(ctx, peer, s) {
		return ErrNotFound // a share outside the audience does not exist for the peer
	}
	return nil
}

func (c *Center) inAudience(ctx context.Context, peer string, s Share) bool {
	a := s.Audience
	switch a.Mode {
	case AudienceAll:
		return true
	case AudiencePeers:
		return slices.Contains(a.Peers, peer)
	case AudienceGroups:
		for _, g := range a.Groups {
			if c.Dir.InGroup != nil && c.Dir.InGroup(ctx, peer, g) {
				return true
			}
		}
		return c.Dir.Assigned != nil && c.Dir.Assigned(ctx, peer, s.Kind, s.ID)
	case AudiencePeople:
		if c.Dir.Person == nil {
			return false
		}
		p := c.Dir.Person(peer)
		return p != "" && slices.Contains(a.People, p)
	}
	return false
}

// --- the shares of this instance --------------------------------------------

// List returns the shares in one direction ("" for both).
func (c *Center) List(ctx context.Context, dir Direction) ([]Share, error) {
	all, err := c.Store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, s := range all {
		if dir == "" || s.Direction == dir {
			out = append(out, s)
		}
	}
	return out, nil
}

// Get returns one share.
func (c *Center) Get(ctx context.Context, id string) (Share, error) { return c.Store.Get(ctx, id) }

// Create makes a share of this instance. The kind checks the resource.
func (c *Center) Create(ctx context.Context, owner string, in Share) (Share, error) {
	k, ok := c.Registry.Get(in.Kind)
	if !ok {
		return Share{}, invalid("unknown kind %q", in.Kind)
	}
	in.ID, in.Owner, in.Direction = uuid.NewString(), cmpOr(in.Owner, owner), DirOut
	if in.State == "" {
		in.State = StateActive
	}
	in.CreatedAt = c.Now().UTC()
	in.UpdatedAt = in.CreatedAt
	if err := c.check(ctx, k, &in); err != nil {
		return Share{}, err
	}
	if err := c.nameFree(ctx, in); err != nil {
		k.Revoke(ctx, in) // free what Validate took
		return Share{}, err
	}
	if err := c.Store.Put(ctx, in); err != nil {
		k.Revoke(ctx, in)
		return Share{}, err
	}
	return in, nil
}

// Patch is the part of a share that may change.
type Patch struct {
	Name     *string         `json:"name,omitempty"`
	Audience *Audience       `json:"audience,omitempty"`
	Access   *Access         `json:"access,omitempty"`
	State    *State          `json:"state,omitempty"`
	Params   json.RawMessage `json:"params,omitempty"`
}

// Update changes a share and tells the bus, so a call that lost its right
// ends at once.
func (c *Center) Update(ctx context.Context, id string, p Patch) (Share, error) {
	s, err := c.Store.Get(ctx, id)
	if err != nil {
		return Share{}, err
	}
	if s.Direction != DirOut {
		return Share{}, invalid("only a share of this instance can be changed")
	}
	k, ok := c.Registry.Get(s.Kind)
	if !ok {
		return Share{}, invalid("unknown kind %q", s.Kind)
	}
	if p.Name != nil {
		s.Name = *p.Name
	}
	if p.Audience != nil {
		s.Audience = *p.Audience
	}
	if p.Access != nil {
		s.Access = *p.Access
	}
	if p.State != nil {
		s.State = *p.State
	}
	if p.Params != nil {
		s.Params = p.Params
	}
	s.UpdatedAt = c.Now().UTC()
	if err := c.check(ctx, k, &s); err != nil {
		return Share{}, err
	}
	if err := c.nameFree(ctx, s); err != nil {
		return Share{}, err
	}
	if err := c.Store.Put(ctx, s); err != nil {
		return Share{}, err
	}
	c.Bus.Publish(Event{Kind: EventShare, Share: id})
	return s, nil
}

// Delete revokes a share: its calls end, the kind frees what it held, and the
// share is gone.
func (c *Center) Delete(ctx context.Context, id string) error {
	s, err := c.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := c.Store.Delete(ctx, id); err != nil {
		return err
	}
	c.Bus.Publish(Event{Kind: EventShare, Share: id})
	if k, ok := c.Registry.Get(s.Kind); ok {
		k.Revoke(ctx, s)
	}
	return nil
}

// Revoke ends a share without deleting it: the owner keeps the record as
// history and nobody can open it. The kind frees what it held.
func (c *Center) Revoke(ctx context.Context, id string) (Share, error) {
	s, err := c.Store.Get(ctx, id)
	if err != nil {
		return Share{}, err
	}
	s.State, s.UpdatedAt = StateRevoked, c.Now().UTC()
	if err := c.Store.Put(ctx, s); err != nil {
		return Share{}, err
	}
	c.Bus.Publish(Event{Kind: EventShare, Share: id})
	if k, ok := c.Registry.Get(s.Kind); ok {
		k.Revoke(ctx, s)
	}
	return s, nil
}

// RevokePeer ends every call of a peer that is no longer paired.
func (c *Center) RevokePeer(peer string) { c.Bus.Publish(Event{Kind: EventPeer, Peer: peer}) }

// AudienceChanged checks every open call again: a group or the devices of a
// person changed.
func (c *Center) AudienceChanged() { c.Bus.Publish(Event{Kind: EventAudience}) }

// Catalog lists the shares a peer may see. A peer that is not paired sees none.
func (c *Center) Catalog(ctx context.Context, peer string) ([]CatalogEntry, error) {
	all, err := c.Store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []CatalogEntry{}
	for _, s := range all {
		if c.visible(ctx, peer, s) != nil {
			continue
		}
		k, _ := c.Registry.Get(s.Kind)
		d := k.Describe(ctx, s)
		if d.Title == "" {
			d.Title = s.Name
		}
		out = append(out, CatalogEntry{ID: s.ID, Kind: s.Kind, Name: s.Name, Access: s.Access, Description: d})
	}
	return out, nil
}

func (c *Center) check(ctx context.Context, k ShareKind, s *Share) error {
	s.Name = strings.TrimSpace(s.Name)
	if err := checkName(s.Name, true); err != nil {
		return err
	}
	if err := c.checkAudience(&s.Audience); err != nil {
		return err
	}
	switch s.State {
	case StateActive, StatePaused, StatePending, StateRevoked:
	default:
		return invalid("unknown state %q", s.State)
	}
	if err := k.Validate(ctx, s); err != nil {
		return err
	}
	// The kind may have named the share after its resource.
	return checkName(s.Name, false)
}

func checkName(n string, emptyOK bool) error {
	if n == "" && emptyOK {
		return nil
	}
	if r := utf8.RuneCountInString(n); r == 0 || r > maxNameRunes {
		return invalid("the name has 1 to %d characters", maxNameRunes)
	}
	if strings.IndexFunc(n, unicode.IsControl) >= 0 {
		return invalid("the name has a control character")
	}
	return nil
}

func (c *Center) checkAudience(a *Audience) error {
	if a.Mode == "" {
		a.Mode = AudienceAll
	}
	clean := func(in []string) []string {
		var out []string
		for _, v := range in {
			if v = strings.TrimSpace(v); v != "" && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
		return out
	}
	a.Peers, a.Groups, a.People = clean(a.Peers), clean(a.Groups), clean(a.People)
	var list *[]string
	switch a.Mode {
	case AudienceAll:
		a.Peers, a.Groups, a.People = nil, nil, nil
		return nil
	case AudiencePeers:
		a.Groups, a.People, list = nil, nil, &a.Peers
	case AudienceGroups:
		a.Peers, a.People, list = nil, nil, &a.Groups
	case AudiencePeople:
		a.Peers, a.Groups, list = nil, nil, &a.People
	default:
		return invalid("unknown audience %q", a.Mode)
	}
	if len(*list) == 0 {
		return invalid("the audience %q needs at least one entry", a.Mode)
	}
	if len(*list) > maxAudience {
		return invalid("the audience has more than %d entries", maxAudience)
	}
	if a.Mode == AudiencePeers && c.Dir.Paired != nil {
		for _, p := range a.Peers {
			if !c.Dir.Paired(p) {
				return invalid("%q is not a paired peer", p)
			}
		}
	}
	return nil
}

func (c *Center) nameFree(ctx context.Context, s Share) error {
	all, err := c.Store.List(ctx)
	if err != nil {
		return err
	}
	for _, o := range all {
		if o.ID != s.ID && o.Direction == s.Direction && o.Kind == s.Kind && o.State != StateRevoked &&
			strings.EqualFold(o.Name, s.Name) {
			return ErrConflict
		}
	}
	return nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// --- the stream ---------------------------------------------------------------

// Serve answers the one request of a stream: catalog, open or cancel. peer is
// the peer ID that the connection authenticated. It closes conn when the
// request is done, and for an open when the call ends.
func (c *Center) Serve(ctx context.Context, conn net.Conn, peer string) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(requestTimeout))
	r := bufio.NewReader(conn)
	line, err := readLine(r, maxRequest)
	if err != nil {
		writeHeader(conn, Header{Status: http.StatusBadRequest, Error: "bad request"})
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var req Request
	if json.Unmarshal(line, &req) != nil || req.V != Version {
		writeHeader(conn, Header{Status: http.StatusBadRequest, Error: "bad request"})
		return
	}
	if c.Dir.Paired == nil || !c.Dir.Paired(peer) {
		writeHeader(conn, Header{Status: http.StatusForbidden, Error: "this peer is not paired"})
		return
	}
	switch req.Op {
	case OpCatalog:
		cat, err := c.Catalog(ctx, peer)
		if err != nil {
			writeHeader(conn, Header{Status: http.StatusInternalServerError, Error: "could not list the shares"})
			return
		}
		writeHeader(conn, Header{Status: http.StatusOK, Catalog: cat})
	case OpCancel:
		if c.cancelCall(peer, req.ID) {
			writeHeader(conn, Header{Status: http.StatusOK})
		} else {
			writeHeader(conn, Header{Status: http.StatusNotFound, Error: "no such call"})
		}
	case OpOpen:
		c.open(ctx, conn, r, peer, req)
	default:
		writeHeader(conn, Header{Status: http.StatusBadRequest, Error: "unknown operation"})
	}
}

func (c *Center) open(ctx context.Context, conn net.Conn, r *bufio.Reader, peer string, req Request) {
	s, err := c.Store.Get(ctx, req.Ref)
	if err != nil || s.Kind != req.Kind {
		writeHeader(conn, Header{Status: http.StatusNotFound, Error: "no such share"})
		return
	}
	if err := c.Authorize(ctx, peer, s, req.Call); err != nil {
		status, msg := http.StatusNotFound, "no such share"
		switch {
		case errors.Is(err, ErrForbidden):
			status, msg = http.StatusForbidden, "not allowed"
		case errors.Is(err, ErrUnsupported):
			status, msg = http.StatusBadRequest, "unknown operation"
		}
		writeHeader(conn, Header{Status: status, Error: msg})
		return
	}
	k, _ := c.Registry.Get(s.Kind)
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ss := &session{id: uuid.NewString(), share: s.ID, peer: peer, op: req.Call, cancel: cancel}
	c.mu.Lock()
	c.active[ss] = struct{}{}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.active, ss)
		c.mu.Unlock()
	}()
	// A recheck that raced the registration above must not be missed.
	if c.Authorize(ctx, peer, s, req.Call) != nil {
		writeHeader(conn, Header{Status: http.StatusNotFound, Error: "no such share"})
		return
	}
	stop := context.AfterFunc(cctx, func() { _ = conn.Close() })
	defer stop()
	writeHeader(conn, Header{Status: http.StatusOK, Call: ss.id})
	// Whatever the peer sent after the request line stays readable through
	// the buffered reader.
	bc := &bufConn{Conn: conn, r: r}
	call := &Call{ID: ss.id, Share: s, Peer: peer, Op: req.Call, Params: req.Params, Conn: bc}
	if err := k.Serve(cctx, call); err != nil && !errors.Is(err, context.Canceled) {
		xlog.Debug("P2P: share call ended", "share", s.ID, "kind", s.Kind, "error", err)
	}
}

type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufConn) Read(p []byte) (int, error) { return b.r.Read(p) }

func (c *Center) cancelCall(peer, id string) bool {
	hit := false
	c.cancelWhere(func(s *session) bool {
		if s.id == id && s.peer == peer {
			hit = true
			return true
		}
		return false
	})
	return hit
}

func (c *Center) cancelWhere(match func(*session) bool) {
	c.mu.Lock()
	var hit []*session
	for s := range c.active {
		if match(s) {
			hit = append(hit, s)
		}
	}
	c.mu.Unlock()
	for _, s := range hit {
		s.cancel()
	}
}

// onEvent ends the calls that lost their right: it asks Authorize again for
// the calls the event touches.
func (c *Center) onEvent(e Event) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c.cancelWhere(func(s *session) bool {
		switch e.Kind {
		case EventPeer:
			if s.peer != e.Peer {
				return false
			}
			return true
		case EventShare:
			if s.share != e.Share {
				return false
			}
		}
		sh, err := c.Store.Get(ctx, s.share)
		return err != nil || c.Authorize(ctx, s.peer, sh, s.op) != nil
	})
}

func writeHeader(w net.Conn, h Header) {
	line, _ := json.Marshal(h)
	_, _ = w.Write(append(line, '\n'))
}

func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		line = append(line, chunk...)
		if len(line) > max {
			return nil, errors.New("p2psharing: line too long")
		}
		if !isPrefix {
			return line, nil
		}
	}
}

// ByRef finds the share of a kind that holds a resource: the folder manager
// and the legacy streams know a share by the ref the kind keeps.
func (c *Center) ByRef(ctx context.Context, kind Kind, ref string) (Share, bool) {
	all, err := c.Store.List(ctx)
	if err != nil {
		return Share{}, false
	}
	for _, s := range all {
		if s.Direction == DirOut && s.Kind == kind && s.Ref == ref {
			return s, true
		}
	}
	return Share{}, false
}
