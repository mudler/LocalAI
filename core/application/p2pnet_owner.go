package application

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"time"

	"github.com/mudler/xlog"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mudler/LocalAI/core/config"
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
	// LastInstanceID is the frontend that released it.
	LastInstanceID string
	// Relays is the p2p_relays list of the identity as JSON, or empty when
	// none was ever recorded.
	Relays    string
	UpdatedAt time.Time
}

func (p2pOwnerRow) TableName() string { return "p2p_identity_owners" }

// p2pOwnerRecord is what a reader of the owner record gets.
type p2pOwnerRecord struct {
	// Instance is empty when the identity was released.
	Instance string
	// Holder is the last frontend that held it.
	Holder string
	// Relays are the relays recorded with the identity; HasRelays tells an
	// empty list from none recorded.
	Relays    []config.P2PRelay
	HasRelays bool
}

type p2pOwnerStore interface {
	// Claim records instance as the holder, with its relays when
	// writeRelays is set.
	Claim(ctx context.Context, peerID, instance string, relays []config.P2PRelay, writeRelays bool) error
	// SaveRelays records the relays, if instance holds the identity.
	SaveRelays(ctx context.Context, peerID, instance string, relays []config.P2PRelay) error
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

func encodeRelays(relays []config.P2PRelay) (string, error) {
	if relays == nil {
		relays = []config.P2PRelay{}
	}
	b, err := json.Marshal(relays)
	return string(b), err
}

func (s gormP2POwners) SaveRelays(ctx context.Context, peerID, instance string, relays []config.P2PRelay) error {
	raw, err := encodeRelays(relays)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Model(&p2pOwnerRow{}).
		Where("peer_id = ? AND instance_id = ?", peerID, instance).
		Updates(map[string]any{"relays": raw, "updated_at": gorm.Expr("CURRENT_TIMESTAMP")}).Error
}

func (s gormP2POwners) Claim(ctx context.Context, peerID, instance string, relays []config.P2PRelay, writeRelays bool) error {
	// The database stamps the time: the clocks of the frontends differ.
	set := map[string]any{"instance_id": instance, "updated_at": gorm.Expr("CURRENT_TIMESTAMP")}
	if writeRelays {
		raw, err := encodeRelays(relays)
		if err != nil {
			return err
		}
		set["relays"] = raw
	}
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
		Updates(map[string]any{"instance_id": "", "last_instance_id": instance, "updated_at": gorm.Expr("CURRENT_TIMESTAMP")})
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
	rec := p2pOwnerRecord{Instance: row.InstanceID, Holder: cmp.Or(row.InstanceID, row.LastInstanceID)}
	if row.Relays != "" {
		if err := json.Unmarshal([]byte(row.Relays), &rec.Relays); err != nil {
			return p2pOwnerRecord{}, false, fmt.Errorf("p2p: reading the relays of peer %s: %w", peerID, err)
		}
		rec.HasRelays = true
	}
	return rec, true, nil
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

// adoptRelays takes the relays recorded with an identity that this frontend
// takes over from another one: the paired devices were told about them. A
// startup override of this frontend wins.
func (n *p2pNet) adoptRelays(peer p2pnet.ID) {
	c := n.cluster.Load()
	if c == nil || n.app.ApplicationConfig().P2PRelayOverrides != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), p2pOwnerTimeout)
	defer cancel()
	rec, found, err := c.store.Lookup(ctx, peer.String())
	if err != nil {
		xlog.Warn("P2P: could not read the relays of the peer identity", "peer", peer.String(), "error", err)
		return
	}
	// The frontend that held it last keeps its own list: it may have been
	// changed since.
	if !found || !rec.HasRelays || rec.Holder == c.self || config.P2PRelaysEqual(n.app.ApplicationConfig().P2P.Relays, rec.Relays) {
		return
	}
	if err := n.app.saveP2PRelays(rec.Relays); err != nil {
		xlog.Warn("P2P: could not keep the relays of the peer identity", "peer", peer.String(), "error", err)
		return
	}
	xlog.Info("P2P: using the relays of the peer identity", "peer", peer.String(), "relays", len(rec.Relays))
}

// recordRelays records a change of relays by the frontend that holds an
// identity. It must not take n.mu: the relay manager saves while a host
// starts.
func (a *Application) recordRelays(relays []config.P2PRelay) {
	n := a.p2p()
	c, peer := n.cluster.Load(), n.owned.Load()
	if c == nil || peer == nil || a.ApplicationConfig().P2PRelayOverrides != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), p2pOwnerTimeout)
	defer cancel()
	if err := c.store.SaveRelays(ctx, peer.String(), c.self, relays); err != nil {
		xlog.Warn("P2P: could not record the relays of the peer identity", "peer", peer.String(), "error", err)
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
	cfg := n.app.ApplicationConfig()
	relays := cfg.P2P.Relays
	// An empty list replaces a recorded one only from the frontend that
	// held the identity already (rt.kept): one that never had relays must
	// not erase them.
	write := cfg.P2PRelayOverrides == nil && (len(relays) > 0 || rt.kept)
	if err := c.store.Claim(ctx, rt.peer.String(), c.self, relays, write); err != nil {
		xlog.Warn("P2P: could not record that this frontend runs the peer identity", "peer", rt.peer.String(), "error", err)
		return
	}
	rt.claimed.Store(true)
	n.owned.Store(&rt.peer)
	n.publishOwnerChange(p2pOwnerClaimed)
}

// releaseIdentity gives up a held identity: the record first, so that the
// next holder never has its own record removed, then the lock.
func (n *p2pNet) releaseIdentity(h *heldIdentity) {
	if h == nil || h.lock == nil {
		return
	}
	released := false
	n.owned.Store(nil)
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
	// kept is set when the host took over the lock of the previous one.
	kept bool
}
