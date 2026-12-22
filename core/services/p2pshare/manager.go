package p2pshare

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Options configure a Manager.
type Options struct {
	// Root is the only tree that a share may be in: the data path.
	Root string
	// StatePath is the JSON file that keeps the shares; empty keeps them in
	// memory only.
	StatePath string
	// Deny lists absolute paths that must never be shared, nor any folder
	// that holds or lies inside one: the identity key, the share state.
	Deny []string
	// Audience says whether a share is offered to a paired peer. It is the
	// extension point of sharing groups. Nil offers a share to the peers in
	// Share.Peers, or to everybody when that list is empty.
	Audience func(peer string, s Share) bool
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Manager keeps the shares of the owner and serves them.
type Manager struct {
	opts     Options
	rootReal string

	mu     sync.Mutex
	shares []Share
	active map[*stream]struct{}
}

// stream is a connection that is serving one share.
type stream struct {
	conn  net.Conn
	peer  string
	share string
}

// NewManager loads the shares from StatePath. The root must exist.
func NewManager(o Options) (*Manager, error) {
	if o.Root == "" {
		return nil, fmt.Errorf("%w: no root to share from", ErrInvalid)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	real, err := filepath.EvalSymlinks(o.Root)
	if err != nil {
		return nil, fmt.Errorf("p2pshare: root: %w", err)
	}
	real, err = filepath.Abs(real)
	if err != nil {
		return nil, fmt.Errorf("p2pshare: root: %w", err)
	}
	m := &Manager{opts: o, rootReal: real, active: map[*stream]struct{}{}}
	if o.StatePath != "" {
		raw, err := os.ReadFile(o.StatePath)
		switch {
		case err == nil:
			if err := json.Unmarshal(raw, &m.shares); err != nil {
				return nil, fmt.Errorf("p2pshare: read %s: %w", o.StatePath, err)
			}
		case !os.IsNotExist(err):
			return nil, fmt.Errorf("p2pshare: read %s: %w", o.StatePath, err)
		}
	}
	return m, nil
}

// List returns every share.
func (m *Manager) List() []Share {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.shares)
}

// Get returns one share.
func (m *Manager) Get(id string) (Share, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.shares {
		if s.ID == id {
			return s, true
		}
	}
	return Share{}, false
}

// Create validates req and adds a share. The folder must be inside the root.
func (m *Manager) Create(req CreateRequest, by string) (Share, error) {
	name := strings.TrimSpace(req.Name)
	if err := validName(name); err != nil {
		return Share{}, err
	}
	kind := req.Kind
	if kind == "" {
		kind = KindPath
	}
	switch kind {
	case KindPath:
	case KindCollection:
		return Share{}, fmt.Errorf("%w: sharing a Files collection", ErrUnsupported)
	default:
		return Share{}, fmt.Errorf("%w: unknown kind %q", ErrInvalid, kind)
	}
	access := req.Access
	if access == "" {
		access = AccessRead
	}
	if access != AccessRead {
		return Share{}, fmt.Errorf("%w: access %q (read only)", ErrUnsupported, access)
	}
	rel, err := m.checkFolder(req.Path)
	if err != nil {
		return Share{}, err
	}
	peers := dedupe(req.Peers)
	s := Share{
		ID: uuid.NewString(), Name: name, Kind: kind, Path: rel, Access: access,
		Peers: peers, CreatedAt: m.opts.Now().UTC(), CreatedBy: by,
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.shares {
		if strings.EqualFold(o.Name, name) {
			return Share{}, ErrConflict
		}
	}
	next := append(slices.Clone(m.shares), s)
	if err := m.save(next); err != nil {
		return Share{}, err
	}
	m.shares = next
	return s, nil
}

// Delete removes a share and ends the streams that serve it.
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	i := slices.IndexFunc(m.shares, func(s Share) bool { return s.ID == id })
	if i < 0 {
		m.mu.Unlock()
		return ErrNotFound
	}
	next := slices.Delete(slices.Clone(m.shares), i, i+1)
	if err := m.save(next); err != nil {
		m.mu.Unlock()
		return err
	}
	m.shares = next
	doomed := m.takeLocked(func(st *stream) bool { return st.share == id })
	m.mu.Unlock()
	closeAll(doomed)
	return nil
}

// RevokePeer ends every stream of a peer that is no longer paired.
func (m *Manager) RevokePeer(peer string) {
	m.mu.Lock()
	doomed := m.takeLocked(func(st *stream) bool { return st.peer == peer })
	m.mu.Unlock()
	closeAll(doomed)
}

// Visible lists the shares that are offered to peer.
func (m *Manager) Visible(peer string) []Share {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Share
	for _, s := range m.shares {
		if m.offered(peer, s) {
			out = append(out, s)
		}
	}
	return out
}

func (m *Manager) offered(peer string, s Share) bool {
	if m.opts.Audience != nil {
		return m.opts.Audience(peer, s)
	}
	return len(s.Peers) == 0 || slices.Contains(s.Peers, peer)
}

// admit checks, and keeps, a stream of peer on a share in one step, so a
// delete that follows finds the stream and closes it.
func (m *Manager) admit(conn net.Conn, peer, id string) (Share, func(), bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.shares {
		if s.ID == id && m.offered(peer, s) {
			st := &stream{conn: conn, peer: peer, share: id}
			m.active[st] = struct{}{}
			return s, func() {
				m.mu.Lock()
				delete(m.active, st)
				m.mu.Unlock()
			}, true
		}
	}
	return Share{}, nil, false
}

func (m *Manager) takeLocked(match func(*stream) bool) []*stream {
	var out []*stream
	for st := range m.active {
		if match(st) {
			out = append(out, st)
			delete(m.active, st)
		}
	}
	return out
}

func closeAll(ss []*stream) {
	for _, st := range ss {
		if r, ok := st.conn.(interface{ Reset() error }); ok {
			_ = r.Reset()
			continue
		}
		_ = st.conn.Close()
	}
}

func (m *Manager) save(shares []Share) error {
	if m.opts.StatePath == "" {
		return nil
	}
	raw, err := json.MarshalIndent(shares, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.opts.StatePath), 0o700); err != nil {
		return err
	}
	tmp := m.opts.StatePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.opts.StatePath)
}

// checkFolder returns the folder as a path relative to the root. It refuses
// anything outside the root, the root itself, a symlink that leaves the root,
// and anything that holds or lies inside a denied path.
func (m *Manager) checkFolder(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("%w: a path is required", ErrInvalid)
	}
	for _, part := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return "", fmt.Errorf("%w: the path must not contain \"..\"", ErrInvalid)
		}
	}
	abs := filepath.Clean(filepath.FromSlash(p))
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(m.rootReal, abs)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%w: the folder does not exist", ErrInvalid)
	}
	rel, err := filepath.Rel(m.rootReal, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: the folder is outside the data path", ErrInvalid)
	}
	if rel == "." {
		return "", fmt.Errorf("%w: the data path itself cannot be shared", ErrInvalid)
	}
	fi, err := os.Stat(real)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%w: the path is not a folder", ErrInvalid)
	}
	for _, d := range m.opts.Deny {
		dr := resolveLoose(d)
		if within(real, dr) || within(dr, real) {
			return "", fmt.Errorf("%w: this folder holds server secrets", ErrInvalid)
		}
	}
	return filepath.ToSlash(rel), nil
}

// resolveLoose resolves symlinks of the longest existing prefix of p.
func resolveLoose(p string) string {
	p = filepath.Clean(p)
	var rest []string
	for cur := p; ; cur = filepath.Dir(cur) {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				r = filepath.Join(r, rest[i])
			}
			return r
		}
		if filepath.Dir(cur) == cur {
			return p
		}
		rest = append(rest, filepath.Base(cur))
	}
}

// within reports whether child is parent or lies below it.
func within(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validName(n string) error {
	if n == "" || utf8.RuneCountInString(n) > 64 {
		return fmt.Errorf("%w: the name has 1 to 64 characters", ErrInvalid)
	}
	for _, r := range n {
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: the name has a control character", ErrInvalid)
		}
	}
	return nil
}

func dedupe(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// cleanRel turns a path of a request into a slash path under the share root:
// "." for the root itself.
func cleanRel(p string) string {
	c := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(p, "\\", "/")), "/")
	if c == "" {
		return "."
	}
	return c
}

// Tree opens the folder of a share as a Tree. The caller closes it.
func (m *Manager) Tree(id string) (Tree, error) {
	s, ok := m.Get(id)
	if !ok || s.Kind != KindPath {
		return nil, ErrNotFound
	}
	return m.openTree(s)
}

// Recheck ends the streams of a peer that the audience no longer offers the
// share to. The sharing center calls it when an audience changed.
func (m *Manager) Recheck() {
	m.mu.Lock()
	doomed := m.takeLocked(func(st *stream) bool {
		for _, s := range m.shares {
			if s.ID == st.share {
				return !m.offered(st.peer, s)
			}
		}
		return true
	})
	m.mu.Unlock()
	closeAll(doomed)
}
