// Package p2pagent shares saved agents with the paired peers of an instance
// and serves their chats over the P2P host.
//
// The owner instance keeps a list of shares: an agent offered to paired
// peers, to all of them or to a named few. A paired peer opens a stream on
// ProtoAgentChat, lists the shares it may use and chats with one of them. The
// chat runs on the owner instance, with the models and tools of the owner;
// nothing of the caller's machine is read, and the stream only carries the
// request body and the streamed answer.
package p2pagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

var (
	// ErrNotFound means the share does not exist.
	ErrNotFound = errors.New("p2pagent: share not found")
	// ErrInvalid wraps the reason a share is refused.
	ErrInvalid = errors.New("p2pagent: invalid share")
	// ErrNotPaired means a peer named by a share is not a paired peer.
	ErrNotPaired = errors.New("p2pagent: the peer is not paired")
)

const maxNameRunes = 80

// Share offers one saved agent to paired peers.
type Share struct {
	ID string `json:"id"`
	// AgentID is the saved agent and OwnerID its owner on this instance.
	AgentID string `json:"agent_id"`
	OwnerID string `json:"owner_id"`
	// Name is what a peer sees as the name of the agent.
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Peers limits the share to these peer IDs; empty means every paired
	// peer. A peer that is not paired never has access, whatever this says.
	// Tools are the tools of the agent that a remote caller may use: IDs of
	// the kind "addon:<id>", "mcp:<name>", "skill:<name>". Empty exposes
	// none: the agent answers as a plain model call.
	Tools     []string  `json:"tools,omitempty"`
	Peers     []string  `json:"peers,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Allows says whether the share is open to the peer, as far as the share
// itself decides. The pairing gate is checked apart.
func (s Share) Allows(peer string) bool {
	return len(s.Peers) == 0 || slices.Contains(s.Peers, peer)
}

// Validate checks the fields a caller sets.
func (s Share) Validate() error {
	bad := func(m string) error { return fmt.Errorf("%w: %s", ErrInvalid, m) }
	if s.AgentID == "" {
		return bad("an agent is needed")
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(s.Name)); n == 0 || n > maxNameRunes {
		return bad(fmt.Sprintf("the name must have 1 to %d characters", maxNameRunes))
	}
	for _, p := range s.Peers {
		if p == "" {
			return bad("a peer ID is empty")
		}
	}
	return nil
}

// Store keeps the shares.
type Store interface {
	// Put creates the share of an agent, or replaces the one the agent has
	// (the ID and the creation time stay).
	Put(ctx context.Context, s Share) (Share, error)
	Get(ctx context.Context, id string) (Share, error)
	List(ctx context.Context) ([]Share, error)
	// Delete removes a share; ErrNotFound when there is none.
	Delete(ctx context.Context, id string) error
}

// NewStore returns a store kept in the file path, or in memory when path is
// empty.
func NewStore(path string) (Store, error) {
	st := &fileStore{path: path, byID: map[string]Share{}}
	if path == "" {
		return st, nil
	}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var list []Share
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, fmt.Errorf("p2pagent: reading %s: %w", path, err)
		}
		for _, s := range list {
			st.byID[s.ID] = s
		}
	}
	return st, nil
}

type fileStore struct {
	path string
	mu   sync.Mutex
	byID map[string]Share
}

func (f *fileStore) saveLocked() error {
	if f.path == "" {
		return nil
	}
	list := make([]Share, 0, len(f.byID))
	for _, s := range f.byID {
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return err
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.path)
}

func (f *fileStore) Put(_ context.Context, s Share) (Share, error) {
	if err := s.Validate(); err != nil {
		return Share{}, err
	}
	s.Name = strings.TrimSpace(s.Name)
	s.Peers = slices.Compact(slices.Sorted(slices.Values(s.Peers)))
	f.mu.Lock()
	defer f.mu.Unlock()
	prev, had := f.byID[s.ID]
	if !had {
		for _, o := range f.byID {
			if o.AgentID == s.AgentID && o.OwnerID == s.OwnerID {
				prev, had = o, true
				break
			}
		}
	}
	if had {
		s.ID, s.CreatedAt = prev.ID, prev.CreatedAt
	} else {
		s.ID, s.CreatedAt = uuid.NewString(), time.Now().UTC()
	}
	old, existed := f.byID[s.ID]
	f.byID[s.ID] = s
	if err := f.saveLocked(); err != nil {
		if existed {
			f.byID[s.ID] = old
		} else {
			delete(f.byID, s.ID)
		}
		return Share{}, err
	}
	return s, nil
}

func (f *fileStore) Get(_ context.Context, id string) (Share, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.byID[id]
	if !ok {
		return Share{}, ErrNotFound
	}
	return s, nil
}

func (f *fileStore) List(context.Context) ([]Share, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Share, 0, len(f.byID))
	for _, s := range f.byID {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (f *fileStore) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.byID[id]
	if !ok {
		return ErrNotFound
	}
	delete(f.byID, id)
	if err := f.saveLocked(); err != nil {
		f.byID[id] = old
		return err
	}
	return nil
}
