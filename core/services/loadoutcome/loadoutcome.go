// Package loadoutcome keeps the outcome of the last load of each model on each
// worker, so an administrator can see that a model did not start, and why.
//
// The state is shared between frontends and lives in memory only (syncstate,
// no store): a load runs on one frontend, and any other frontend may be asked
// about it. A frontend that starts later knows only the loads that end after
// its start.
package loadoutcome

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/syncstate"
	"github.com/mudler/xlog"
)

// Status of a finished load.
const (
	StatusLoaded = "loaded"
	StatusFailed = "failed"
)

// maxErrorBytes bounds an error on the message bus. A backend can put a whole
// stack trace in it.
const maxErrorBytes = 4096

var (
	// ErrNotFound means there is no failed load to dismiss.
	ErrNotFound = errors.New("no failed load of this model")
	// ErrReplaced means another load of the model ended since the caller looked.
	ErrReplaced = errors.New("a newer load of this model has ended")
)

// Outcome is the result of the last load of one model on one worker.
type Outcome struct {
	Model string `json:"model"`
	// NodeID and NodeName name the worker. Both are empty for a model that
	// the server itself loaded.
	NodeID   string `json:"node_id,omitempty"`
	NodeName string `json:"node_name,omitempty"`
	Replica  int    `json:"replica"`
	Backend  string `json:"backend,omitempty"`
	Status   string `json:"status" enums:"loaded,failed"`
	Error    string `json:"error,omitempty"`
	// StartedAt and EndedAt bound the load, on the clock of the server.
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	// Dismissed is set when an administrator put the failure aside. The
	// next load clears it.
	Dismissed bool `json:"dismissed,omitempty"`
}

// Service records and lists outcomes.
type Service struct {
	// mu makes a dismissal atomic against a record of this process.
	mu sync.Mutex
	m  *syncstate.SyncedMap[string, Outcome]
}

func key(modelName, nodeID string) string { return nodeID + "/" + modelName }

// New starts a service. bus is nil on a single server.
func New(ctx context.Context, bus messaging.Broadcaster) (*Service, error) {
	s := &Service{m: syncstate.New(syncstate.Config[string, Outcome]{
		Name: "models.load_outcomes",
		Key:  func(o Outcome) string { return key(o.Model, o.NodeID) },
		Nats: bus,
	})}
	if err := s.m.Start(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Close stops the sync with the other frontends.
func (s *Service) Close() error { return s.m.Close() }

// Record keeps the outcome of a load that ended now. A nil err is a success,
// which also clears the previous failure of the model on that worker.
func (s *Service) Record(o Outcome, err error) {
	if o.Model == "" {
		return
	}
	o.EndedAt = time.Now()
	o.Status, o.Error, o.Dismissed = StatusLoaded, "", false
	if err != nil {
		o.Status, o.Error = StatusFailed, truncate(err.Error())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.set(o)
}

func (s *Service) set(o Outcome) {
	if err := s.m.Set(context.Background(), o); err != nil {
		xlog.Warn("Failed to record the outcome of a model load", "model", o.Model, "error", err)
	}
}

// List returns the outcomes, the newest first.
func (s *Service) List() []Outcome {
	out := s.m.List()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].EndedAt.Equal(out[j].EndedAt) {
			return out[i].EndedAt.After(out[j].EndedAt)
		}
		return key(out[i].Model, out[i].NodeID) < key(out[j].Model, out[j].NodeID)
	})
	return out
}

// Dismiss puts a failure aside. endedAt names the failure the caller saw, so a
// newer one is never hidden unseen.
func (s *Service) Dismiss(modelName, nodeID string, endedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.m.Get(key(modelName, nodeID))
	if !ok || o.Status != StatusFailed {
		return ErrNotFound
	}
	if !o.EndedAt.Equal(endedAt) {
		return ErrReplaced
	}
	o.Dismissed = true
	s.set(o)
	return nil
}

func truncate(s string) string {
	if len(s) <= maxErrorBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxErrorBytes], "") + "…"
}
