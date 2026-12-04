package application

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"time"

	"github.com/mudler/xlog"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/p2pnet"
)

// Frontends that share a data path share one peer identity, and only the one
// that holds its advisory lock runs P2P. The owner record says which frontend
// that is. It is information only: the lock stays the one mutual exclusion.

// p2pOwnerTimeout bounds one read or write of the owner record.
const p2pOwnerTimeout = 5 * time.Second

// p2pReleaseJitter spreads the retries of the frontends that wait for an
// identity its owner just released.
const p2pReleaseJitter = 2 * time.Second

// p2pOwnerRow is the owner record of one peer identity.
type p2pOwnerRow struct {
	PeerID string `gorm:"primaryKey"`
	// InstanceID is the frontend that runs the identity, or empty after it
	// released it. The row stays: it tells a released identity from one that
	// no frontend ever recorded (an older release records nothing).
	InstanceID string
	UpdatedAt  time.Time
}

func (p2pOwnerRow) TableName() string { return "p2p_identity_owners" }

// p2pOwnerRecord is what a reader of the owner record gets.
type p2pOwnerRecord struct {
	// Instance is empty when the identity was released.
	Instance string
}

type p2pOwnerStore interface {
	Claim(ctx context.Context, peerID, instance string) error
	// Release gives the identity up, if instance still holds it; released
	// says whether it did.
	Release(ctx context.Context, peerID, instance string) (released bool, err error)
	Lookup(ctx context.Context, peerID string) (p2pOwnerRecord, bool, error)
}

type gormP2POwners struct{ db *gorm.DB }

func newP2POwnerStore(db *gorm.DB) p2pOwnerStore { return gormP2POwners{db: db} }

func migrateP2POwners(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).AutoMigrate(&p2pOwnerRow{})
}

func (s gormP2POwners) Claim(ctx context.Context, peerID, instance string) error {
	// The database stamps the time: the clocks of the frontends differ.
	set := map[string]any{"instance_id": instance, "updated_at": gorm.Expr("CURRENT_TIMESTAMP")}
	row := map[string]any{"peer_id": peerID}
	for k, v := range set {
		row[k] = v
	}
	return s.db.WithContext(ctx).Model(&p2pOwnerRow{}).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "peer_id"}},
		DoUpdates: clause.Assignments(set),
	}).Create(row).Error
}

func (s gormP2POwners) Release(ctx context.Context, peerID, instance string) (bool, error) {
	res := s.db.WithContext(ctx).Model(&p2pOwnerRow{}).
		Where("peer_id = ? AND instance_id = ?", peerID, instance).
		Updates(map[string]any{"instance_id": "", "updated_at": gorm.Expr("CURRENT_TIMESTAMP")})
	return res.RowsAffected > 0, res.Error
}

func (s gormP2POwners) Lookup(ctx context.Context, peerID string) (p2pOwnerRecord, bool, error) {
	var row p2pOwnerRow
	err := s.db.WithContext(ctx).Where("peer_id = ?", peerID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return p2pOwnerRecord{}, false, nil
	}
	if err != nil {
		return p2pOwnerRecord{}, false, fmt.Errorf("p2p: reading which frontend runs peer %s: %w", peerID, err)
	}
	return p2pOwnerRecord{Instance: row.InstanceID}, true, nil
}

// p2pCluster is what the P2P layer of a distributed frontend needs to work as
// one with the others. A standalone server has none.
type p2pCluster struct {
	self  string
	store p2pOwnerStore
	bus   messaging.Broadcaster
	// replies is the peer link; live says whether a replica is alive.
	replies messaging.ProcessReplies
	live    func(ctx context.Context, instance string) (bool, error)
}

// heldIdentity is the lock of a peer identity that outlives the host, so that
// a restart of the host does not give the identity away.
type heldIdentity struct {
	lock *advisorylock.HeldLock
	peer p2pnet.ID
}

// startP2PCluster wires the P2P layer to the cluster, before any host starts.
func (a *Application) startP2PCluster() error {
	d := a.distributed
	if d == nil {
		return nil
	}
	n := a.p2p()
	c := &p2pCluster{self: a.ApplicationConfig().Distributed.InstanceID, store: newP2POwnerStore(a.distributedDB())}
	if d.Broadcaster != nil {
		c.bus = d.Broadcaster
	}
	if d.Replies != nil && d.Instances != nil {
		c.replies = d.Replies
		c.live = func(ctx context.Context, instance string) (bool, error) {
			list, err := d.Instances.ListLive(ctx, cluster.InstanceLiveness)
			if err != nil {
				return false, err
			}
			return slices.ContainsFunc(list, func(i cluster.LiveInstance) bool { return i.ID == instance }), nil
		}
	}
	n.cluster.Store(c)
	if err := n.watchOwnerChanges(); err != nil {
		return err
	}
	return n.serveOwnerCalls()
}

// watchOwnerChanges follows the claims and releases of the other frontends.
func (n *p2pNet) watchOwnerChanges() error {
	c := n.cluster.Load()
	if c == nil || c.bus == nil {
		return nil
	}
	sub, err := messaging.SubscribeJSON(c.bus, messaging.SubjectP2POwnerChanged, func(e messaging.CacheInvalidateEvent) {
		n.owner.invalidate()
		if e.Op == p2pOwnerReleased {
			// Not on this goroutine: the publisher may hold its own lock,
			// and an in-process bus delivers synchronously.
			go n.retryIdentitySoon()
		}
	})
	if err != nil {
		return fmt.Errorf("p2p: following the owner of the peer identity: %w", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.clusterSubs = append(n.clusterSubs, sub)
	return nil
}

const (
	p2pOwnerClaimed  = "claimed"
	p2pOwnerReleased = "released"
)

func (n *p2pNet) publishOwnerChange(op string) {
	c := n.cluster.Load()
	if c == nil || c.bus == nil {
		return
	}
	if err := c.bus.Publish(messaging.SubjectP2POwnerChanged, messaging.CacheInvalidateEvent{Op: op}); err != nil {
		xlog.Debug("P2P: could not broadcast a change of owner", "op", op, "error", err)
	}
}

// retryIdentitySoon brings a pending retry of the identity forward.
func (n *p2pNet) retryIdentitySoon() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.identityRetry != nil && !n.closed {
		// #nosec G404 -- spreads the retries of equal frontends; no secret.
		n.identityRetry.Reset(rand.N(p2pReleaseJitter))
	}
}

// claimOwner records that this frontend runs the identity of rt. A failure is
// retried at the next check of the identity lock.
func (n *p2pNet) claimOwner(rt *p2pRuntime) {
	c := n.cluster.Load()
	if c == nil || rt.idLock == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), p2pOwnerTimeout)
	defer cancel()
	if err := c.store.Claim(ctx, rt.peer.String(), c.self); err != nil {
		xlog.Warn("P2P: could not record that this frontend runs the peer identity", "peer", rt.peer.String(), "error", err)
		return
	}
	rt.claimed.Store(true)
	n.publishOwnerChange(p2pOwnerClaimed)
}

// releaseIdentity gives up a held identity: the record first, so that the
// next holder never has its own record removed, then the lock.
func (n *p2pNet) releaseIdentity(h *heldIdentity) {
	if h == nil || h.lock == nil {
		return
	}
	released := false
	if c := n.cluster.Load(); c != nil {
		ctx, cancel := context.WithTimeout(context.Background(), p2pOwnerTimeout)
		defer cancel()
		var err error
		if released, err = c.store.Release(ctx, h.peer.String(), c.self); err != nil {
			xlog.Warn("P2P: could not remove the record of the frontend that runs the peer identity", "peer", h.peer.String(), "error", err)
		}
	}
	h.lock.Close()
	// After the lock, so that a frontend that retries at once can take it.
	if released {
		n.publishOwnerChange(p2pOwnerReleased)
	}
}

// p2pOwnerFields is the part of a runtime that concerns the owner record.
type p2pOwnerFields struct {
	peer    p2pnet.ID
	claimed atomic.Bool
}
