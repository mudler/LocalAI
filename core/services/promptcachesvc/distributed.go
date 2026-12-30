package promptcachesvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
	"github.com/mudler/xlog"
)

// Sender sends the prompt cache verbs to one worker. It is
// nodes.PromptCacheControl; the carrier holder implements it.
type Sender interface {
	PromptCacheSync(ctx context.Context, nodeID string, req workerctl.PromptCacheSyncRequest, timeout time.Duration) (*workerctl.PromptCacheSyncReply, error)
	PromptCacheUsage(ctx context.Context, nodeID string, timeout time.Duration) (*workerctl.PromptCacheUsageReply, error)
}

// Peer is one worker that may hold a disk tier.
type Peer struct {
	ID   string
	Name string
	// Incarnation is the worker process the registry last heard from.
	Incarnation string
	// Online is false for a worker the registry knows to be away: it is not
	// asked, and its purges wait in the log.
	Online bool
	// LowFreeMiB is the low free space mark an administrator set for this
	// worker, 0 for the cluster value.
	LowFreeMiB int
}

// Default timings of Distributed.
const (
	DefaultSyncInterval = 30 * time.Second
	DefaultCallTimeout  = 30 * time.Second
	// storePurgeTimeout bounds the deletion from the central store.
	storePurgeTimeout = 2 * time.Minute
	// purgePage bounds the purges of one sync request.
	purgePage = 256
)

// ErrNodeUnreachable marks the report of a worker that did not answer.
var ErrNodeUnreachable = errors.New("the node did not answer")

// Distributed is Nodes for a cluster of workers. Each worker owns the files
// of its tier; the frontends own the settings and the purges, which they keep
// once in the Ledger and send to every worker with promptcache.sync.
//
// Multi-frontend: every frontend may record a purge and fan it out at once;
// the bring-up of workers that missed something (offline, restarted, a
// settings change) runs on one frontend at a time (Lock). A purge sent twice
// is harmless: the worker skips a sequence it applied, and a purge of
// everything or of a model deletes only files used before it was asked for.
type Distributed struct {
	Ledger Ledger
	Sender Sender
	// Peers lists the workers of the cluster.
	Peers func(ctx context.Context) ([]Peer, error)
	// Settings gives the settings in force for the cluster.
	Settings func() workerctl.PromptCacheSettings
	// Store is the central store of the cluster copy, nil without one. A
	// purge covers it also while the copy is off.
	Store CentralStore
	// StoreStatus gives the state of the cluster copy for the report. Nil,
	// or a nil answer, leaves it out.
	StoreStatus func(ctx context.Context) *ClusterStatus
	// Lock runs fn on one frontend of the cluster at a time and reports
	// whether it ran. Nil runs fn here.
	Lock func(ctx context.Context, fn func() error) (bool, error)

	Interval  time.Duration
	Timeout   time.Duration
	Retention time.Duration
	Now       func() time.Time

	kick chan struct{}
	once sync.Once

	// seen is the last answer of each worker, for the metrics of this
	// frontend. Per instance: every frontend asks every worker itself.
	seenMu sync.Mutex
	seen   map[string]seenNode
}

type seenNode struct {
	name    string
	cluster *workerctl.PromptCacheClusterUsage
}

// CentralStore is the store of the cluster copy (promptcachesvc/cluster).
type CentralStore interface {
	Purge(ctx context.Context, s Scope) (pc.Result, error)
}

var _ Nodes = (*Distributed)(nil)

func (d *Distributed) init() {
	d.once.Do(func() {
		d.kick = make(chan struct{}, 1)
		if d.Interval <= 0 {
			d.Interval = DefaultSyncInterval
		}
		if d.Timeout <= 0 {
			d.Timeout = DefaultCallTimeout
		}
		if d.Retention <= 0 {
			d.Retention = DefaultPurgeRetention
		}
		if d.Now == nil {
			d.Now = time.Now
		}
	})
}

// Purge records the purge in the log, deletes from the central store, then
// sends the purge to every online worker. The order matters: the log first, so
// that the store refuses an upload that a worker started before; the store
// before the workers, so that no worker pulls back what it deletes.
//
// A worker that does not answer gets the purge from the log when it is back.
// An error of the store does not stop the workers; it is returned, because
// objects are left until the sweep of the store. The result sums what the
// store and the workers that answered deleted.
func (d *Distributed) Purge(ctx context.Context, s Scope) (pc.Result, error) {
	d.init()
	if !s.All && s.Model16 == "" && len(s.NSIDs) == 0 {
		return pc.Result{}, ErrNoScope
	}
	if _, err := d.Ledger.AddPurge(ctx, s, d.Now()); err != nil {
		return pc.Result{}, err
	}
	var (
		total    pc.Result
		storeErr error
	)
	if d.Store != nil {
		// The purge is in the log, so it must run also when the client that
		// asked for it goes away. The sweep of the store finishes one that
		// does not end here.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storePurgeTimeout)
		total, storeErr = d.Store.Purge(sctx, s)
		cancel()
		if storeErr != nil {
			storeErr = fmt.Errorf("purging the central prompt cache store: %w", storeErr)
		}
	}
	r, err := d.SyncAll(ctx)
	total.Files += r.Files
	total.Bytes += r.Bytes
	return total, errors.Join(storeErr, err)
}

// ClusterStatus is the state of the cluster copy; nil when this cluster has
// none.
func (d *Distributed) ClusterStatus(ctx context.Context) *ClusterStatus {
	if d.StoreStatus == nil {
		return nil
	}
	return d.StoreStatus(ctx)
}

// Usage asks every worker for its usage. A worker that is offline or does not
// answer is in the report with its error, so the view shows every node.
func (d *Distributed) Usage(ctx context.Context) ([]NodeReport, error) {
	d.init()
	peers, err := d.Peers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]NodeReport, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		out[i] = NodeReport{Node: p.Name, NodeID: p.ID}
		if !p.Online {
			out[i].Error = "offline"
			continue
		}
		wg.Add(1)
		go func(i int, p Peer) {
			defer wg.Done()
			out[i] = d.usageOf(ctx, p)
		}(i, p)
	}
	wg.Wait()
	d.remember(out)
	return out, nil
}

// remember keeps the counters of the workers for the metrics. A worker that
// did not answer keeps its last ones; one that left the cluster goes.
func (d *Distributed) remember(reports []NodeReport) {
	d.seenMu.Lock()
	defer d.seenMu.Unlock()
	next := make(map[string]seenNode, len(reports))
	for _, r := range reports {
		s := seenNode{name: r.Node, cluster: r.Cluster}
		if r.Error != "" && r.Cluster == nil {
			s.cluster = d.seen[r.NodeID].cluster
		}
		next[r.NodeID] = s
	}
	d.seen = next
}

// NodeName is the name of a worker, or its id when it was not seen yet.
func (d *Distributed) NodeName(id string) string {
	d.seenMu.Lock()
	defer d.seenMu.Unlock()
	if n := d.seen[id].name; n != "" {
		return n
	}
	return id
}

// lastCluster are the counters each worker last reported, by name.
func (d *Distributed) lastCluster() map[string]workerctl.PromptCacheClusterUsage {
	d.seenMu.Lock()
	defer d.seenMu.Unlock()
	out := map[string]workerctl.PromptCacheClusterUsage{}
	for _, s := range d.seen {
		if s.cluster != nil {
			out[s.name] = *s.cluster
		}
	}
	return out
}

func (d *Distributed) usageOf(ctx context.Context, p Peer) NodeReport {
	r := NodeReport{Node: p.Name, NodeID: p.ID}
	reply, err := d.Sender.PromptCacheUsage(ctx, p.ID, d.Timeout)
	if err != nil {
		if isNoRoute(err) {
			// No route also covers a worker older than the verb.
			r.Error = ErrNodeUnreachable.Error()
			return r
		}
		r.Error = fmt.Sprintf("%v: %v", ErrNodeUnreachable, err)
		return r
	}
	r.Enabled = reply.Enabled
	r.OffReason = reply.OffReason
	if reply.Error != "" {
		r.Error = reply.Error
	}
	if len(reply.Usage) > 0 {
		if err := json.Unmarshal(reply.Usage, &r.NodeUsage); err != nil {
			r.Error = "unreadable usage: " + err.Error()
		}
	}
	if u := reply.Cluster; u != nil {
		r.Cluster = u
	}
	return r
}

// isNoRoute reports an ErrNoRoute of package nodes without importing it: the
// error wraps workerctl.ErrNoRoute.
func isNoRoute(err error) bool { return errors.Is(err, workerctl.ErrNoRoute) }

// SyncAll brings every online worker up to date that needs it, at once, and
// sums what their purges deleted.
func (d *Distributed) SyncAll(ctx context.Context) (pc.Result, error) {
	return d.sync(ctx, "")
}

// SyncNode brings one worker up to date if it needs it. The router calls it
// before the worker starts a backend: a worker that just joined knows the
// settings only from the next pass, and a backend keeps the ones it started
// with until its model loads again.
func (d *Distributed) SyncNode(ctx context.Context, nodeID string) error {
	_, err := d.sync(ctx, nodeID)
	return err
}

// sync is SyncAll for the worker with the id only, or for all of them for "".
func (d *Distributed) sync(ctx context.Context, only string) (pc.Result, error) {
	d.init()
	peers, err := d.Peers(ctx)
	if err != nil {
		return pc.Result{}, err
	}
	state, err := d.Ledger.Nodes(ctx)
	if err != nil {
		return pc.Result{}, err
	}
	last, err := d.Ledger.LastSeq(ctx)
	if err != nil {
		return pc.Result{}, err
	}
	settings := d.Settings()
	var (
		mu    sync.Mutex
		total pc.Result
		wg    sync.WaitGroup
	)
	for _, p := range peers {
		if !p.Online || (only != "" && p.ID != only) {
			continue
		}
		settings := ForNode(settings, p.LowFreeMiB)
		row, known := state[p.ID]
		if known && !needsSync(p, row, settings.Version, last) {
			continue
		}
		wg.Add(1)
		go func(p Peer, row NodeSync, settings workerctl.PromptCacheSettings) {
			defer wg.Done()
			r, err := d.syncNode(ctx, p, row, settings)
			if err != nil {
				if isNoRoute(err) {
					xlog.Debug("prompt cache sync: no route to the node; it gets the purges when it is back", "node", p.Name, "error", err)
				} else {
					xlog.Warn("prompt cache sync of a node failed; it gets the purges at the next pass", "node", p.Name, "error", err)
				}
			}
			mu.Lock()
			total.Files += r.Files
			total.Bytes += r.Bytes
			mu.Unlock()
		}(p, row, settings)
	}
	wg.Wait()
	return total, nil
}

// needsSync reports whether a worker is behind: a purge it has not applied,
// a full purge owed, other settings, or a restart that lost them.
func needsSync(p Peer, row NodeSync, version string, last int64) bool {
	return row.PurgedThrough < last ||
		row.FullPurgeAt != nil ||
		row.SettingsVersion != version ||
		(p.Incarnation != "" && p.Incarnation != row.Incarnation)
}

// syncNode sends the settings and the purges the worker has not applied, a
// page at a time, and records each answer.
func (d *Distributed) syncNode(ctx context.Context, p Peer, row NodeSync, settings workerctl.PromptCacheSettings) (pc.Result, error) {
	var total pc.Result
	cursor := row.PurgedThrough
	full := row.FullPurgeAt
	for {
		tombs, err := d.Ledger.PurgesAfter(ctx, cursor, purgePage)
		if err != nil {
			return total, err
		}
		now := d.Now()
		req := workerctl.PromptCacheSyncRequest{Settings: &settings, PurgedThrough: cursor}
		if full != nil {
			// The log dropped purges this worker missed: everything used
			// before the newest of them goes. It carries the sequence of the
			// cursor, which the worker has not seen as a purge.
			req.Purges = append(req.Purges, workerctl.PromptCachePurge{Seq: cursor, All: true, AgeMs: ageMs(now, *full)})
		}
		for _, t := range tombs {
			s := t.Scope()
			req.Purges = append(req.Purges, workerctl.PromptCachePurge{
				Seq: t.Seq, All: s.All, Model16: s.Model16, NSIDs: s.NSIDs, AgeMs: ageMs(now, t.CreatedAt),
			})
		}
		reply, err := d.Sender.PromptCacheSync(ctx, p.ID, req, d.Timeout)
		if err != nil {
			return total, err
		}
		total.Files += reply.Files
		total.Bytes += reply.Bytes
		// The worker says how far it got; on success it got through the
		// page. Its own cursor may be ahead when another frontend synced it.
		next := max(cursor, reply.PurgedThrough)
		if len(tombs) > 0 && reply.Success {
			next = max(next, tombs[len(tombs)-1].Seq)
		}
		var done *time.Time
		if full != nil && reply.Success {
			done = full
		}
		if err := d.Ledger.RecordSync(ctx, NodeSync{
			NodeID: p.ID, Incarnation: reply.Incarnation, SettingsVersion: reply.SettingsVersion, PurgedThrough: next,
		}, done); err != nil {
			return total, err
		}
		if !reply.Success {
			return total, fmt.Errorf("the node refused the sync: %s", reply.Error)
		}
		full = nil
		cursor = next
		if len(tombs) < purgePage {
			return total, nil
		}
	}
}

func ageMs(now, at time.Time) int64 {
	return max(now.Sub(at).Milliseconds(), 0)
}

// Tick prunes the log and brings up the workers that missed something: the
// pass that runs on one frontend at a time.
func (d *Distributed) Tick(ctx context.Context) error {
	d.init()
	peers, err := d.Peers(ctx)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(peers))
	for _, p := range peers {
		ids = append(ids, p.ID)
	}
	if err := d.Ledger.EnsureNodes(ctx, ids); err != nil {
		return err
	}
	if err := d.Ledger.ForgetNodes(ctx, ids); err != nil {
		return err
	}
	if n, err := d.Ledger.Prune(ctx, d.Now().Add(-d.Retention)); err != nil {
		return err
	} else if n > 0 {
		xlog.Debug("prompt cache purge log pruned", "purges", n)
	}
	_, err = d.SyncAll(ctx)
	return err
}

// Kick asks the loop for a pass now, for a change of the settings. It never
// blocks.
func (d *Distributed) Kick() {
	d.init()
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

// Run runs Tick every Interval and on each Kick until ctx ends.
func (d *Distributed) Run(ctx context.Context) {
	d.init()
	t := time.NewTicker(d.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-d.kick:
		}
		run := func() error { return d.Tick(ctx) }
		var err error
		if d.Lock != nil {
			_, err = d.Lock(ctx, run)
		} else {
			err = run()
		}
		if err != nil && ctx.Err() == nil {
			xlog.Warn("prompt cache sync pass failed", "error", err)
		}
	}
}
