package cluster

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// LocalOwnership is the record of who holds the tunnel of each worker, for a
// deployment with one frontend. It keeps in memory what Registry keeps in the
// node_connections table.
//
// The table exists so that several replicas agree on the owner of a worker and
// measure a departure on one clock. One process has nothing to agree on: every
// tunnel is held here or by nobody, and its own clock is the only clock. So
// the record needs no database, and it is lost with the process, as the
// tunnels are. A worker dials again after a restart and the claim is made
// again.
//
// It keeps the contract of Registry. An epoch is unique and is compared for
// equality only. Release matches the owner and the epoch and records the
// departure. Presence reads a departure as gone only when it is older than the
// grace, and a node with no record is PresenceUnknown.
type LocalOwnership struct {
	mu    sync.Mutex
	rows  map[string]localConnection
	epoch int64
	now   func() time.Time
}

type localConnection struct {
	owner          string
	epoch          int64
	disconnectedAt time.Time
}

// NewLocalOwnership returns an empty record.
func NewLocalOwnership() *LocalOwnership {
	return &LocalOwnership{
		rows: map[string]localConnection{},
		// Epochs start at the clock so that a claim after a restart never
		// repeats the epoch of a claim before it. Nothing persists an epoch
		// today; this keeps the promise of uniqueness if something ever does.
		epoch: time.Now().UnixNano(),
		now:   time.Now,
	}
}

// SetNow replaces the clock. Specs use it to move past a grace.
func (o *LocalOwnership) SetNow(now func() time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.now = now
}

// Claim records ownerID as the holder of the tunnel of nodeID and returns the
// epoch of the claim. A claim replaces the one before it.
func (o *LocalOwnership) Claim(_ context.Context, nodeID, ownerID string) (int64, error) {
	if ownerID == "" {
		return 0, fmt.Errorf("claiming connection for node %q: the owner is empty", nodeID)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.epoch++
	o.rows[nodeID] = localConnection{owner: ownerID, epoch: o.epoch}
	return o.epoch, nil
}

// Release drops the claim that ownerID made at epoch and records the departure.
// A claim that is no longer the live one is ErrNoConnection.
func (o *LocalOwnership) Release(_ context.Context, nodeID, ownerID string, epoch int64) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	row, ok := o.rows[nodeID]
	if !ok || row.owner == "" || row.owner != ownerID || row.epoch != epoch {
		return fmt.Errorf("releasing connection for node %q held by %q at epoch %d: %w", nodeID, ownerID, epoch, ErrNoConnection)
	}
	row.owner = ""
	row.disconnectedAt = o.now()
	o.rows[nodeID] = row
	return nil
}

// Owner returns the holder of the tunnel of nodeID and the epoch of its claim,
// or ErrNoConnection when nobody holds it.
func (o *LocalOwnership) Owner(_ context.Context, nodeID string) (string, int64, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	row, ok := o.rows[nodeID]
	if !ok || row.owner == "" {
		return "", 0, fmt.Errorf("looking up live owner of node %q: %w", nodeID, ErrNoConnection)
	}
	return row.owner, row.epoch, nil
}

// Presence reports what is known about the tunnel of nodeID. See
// Registry.Presence: only PresenceGone may be read as absence.
func (o *LocalOwnership) Presence(_ context.Context, nodeID string, grace time.Duration) (Presence, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	row, ok := o.rows[nodeID]
	switch {
	case !ok:
		return PresenceUnknown, nil
	case row.owner != "":
		return PresenceConnected, nil
	case o.now().Sub(row.disconnectedAt) > grace:
		return PresenceGone, nil
	default:
		return PresenceReconnecting, nil
	}
}

// ConnectedAmong returns the nodes of nodeIDs whose tunnel is held, and those
// that owner holds. See Registry.ConnectedAmong: it is a routing fact and never
// absence.
func (o *LocalOwnership) ConnectedAmong(_ context.Context, nodeIDs []string, owner string) (held []string, heldByOwner []string, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, id := range nodeIDs {
		row, ok := o.rows[id]
		if !ok || row.owner == "" {
			continue
		}
		held = append(held, id)
		if row.owner == owner {
			heldByOwner = append(heldByOwner, id)
		}
	}
	return held, heldByOwner, nil
}

// PurgeDepartedBefore forgets the departures that are older than olderThan and
// returns how many went. A held claim is never touched.
func (o *LocalOwnership) PurgeDepartedBefore(_ context.Context, olderThan time.Duration) (int64, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var n int64
	for id, row := range o.rows {
		if row.owner == "" && o.now().Sub(row.disconnectedAt) > olderThan {
			delete(o.rows, id)
			n++
		}
	}
	return n, nil
}
