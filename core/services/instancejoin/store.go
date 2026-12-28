package instancejoin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/pkg/atomicfile"
)

// Under the data path of the instance that joins:
//
//	joined/join.json   the join (this file, mode 0600)
//	joined/models      the models that the other instance staged here
//	joined/data        the own credential of the node and the process ledger
const (
	joinDir  = "joined"
	joinFile = "join.json"
)

// Offer is what this instance lends to the instance it joined.
type Offer struct {
	// Enabled is off when the admin paused the offer: the worker is stopped
	// and the other instance drains this node, and the join is kept.
	Enabled bool `json:"enabled"`
	// MaxLoads caps the models of the other instance loaded here at once.
	// 0 is no cap.
	MaxLoads int `json:"max_loads"`
	// MemoryPercent caps the share of the GPU memory of this machine that the
	// other instance may place models in (the VRAM budget of the node). 0 is
	// no cap.
	MemoryPercent int `json:"memory_percent"`
}

// Validate checks the limits of an offer.
func (o Offer) Validate() error {
	if o.MaxLoads < 0 || o.MaxLoads > 64 {
		return errors.New("max_loads must be between 0 (no cap) and 64")
	}
	if o.MemoryPercent < 0 || o.MemoryPercent > 100 {
		return errors.New("memory_percent must be between 0 (no cap) and 100")
	}
	return nil
}

// record is the join as it is kept on disk.
type record struct {
	// URL, Instance and Name are those of the instance joined.
	URL      string `json:"url"`
	Instance string `json:"instance"`
	Name     string `json:"name,omitempty"`
	// NodeName is the name of this instance on the other one.
	NodeName string    `json:"node_name"`
	Offer    Offer     `json:"offer"`
	JoinedAt time.Time `json:"joined_at"`
	// Token is the join token until the first registration. After it the
	// worker holds its own credential, and the token is dropped.
	Token string `json:"token,omitempty"`
	// Ended is the reason the join ended without a Leave: the other instance
	// refused this node or asked it to stop. A join that ended does not
	// connect at start; the admin leaves and joins with a new link.
	Ended string `json:"ended,omitempty"`
}

type store struct{ dir string }

func (s store) path() string { return filepath.Join(s.dir, joinFile) }

func (s store) load() (*record, error) {
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the join: %w", err)
	}
	var r record
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("reading the join in %s: %w", s.path(), err)
	}
	return &r, nil
}

func (s store) save(r *record) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", s.dir, err)
	}
	return atomicfile.WriteJSON(s.path(), r, 0o600)
}

// clear removes the join and everything the worker kept: its credential, its
// staged models and its ledger. It runs after the worker stopped.
func (s store) clear() error {
	return os.RemoveAll(s.dir)
}
