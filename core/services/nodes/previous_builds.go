package nodes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/xlog"
)

// PreviousBuildControl sends backend.previous to one worker. Ask only a worker
// whose backend.list says KeepsPrevious: on an older one the verb has no
// route, which reads as a node that went away.
type PreviousBuildControl interface {
	BackendPrevious(ctx context.Context, nodeID string, req workerctl.BackendPreviousRequest) (*workerctl.BackendUpgradeReply, error)
}

var _ PreviousBuildControl = (*nodeControl)(nil)

// previousBuildTimeout bounds backend.previous. A roll back downloads nothing:
// it stops the backend, starts the kept build once to check it, and starts the
// stopped processes again.
const previousBuildTimeout = 5 * time.Minute

// BackendPrevious sends backend.previous over the link of the carrier.
func (a *nodeControl) BackendPrevious(ctx context.Context, nodeID string, req workerctl.BackendPreviousRequest) (*workerctl.BackendUpgradeReply, error) {
	reply, err := boundedCall[workerctl.BackendPreviousRequest, workerctl.BackendUpgradeReply](ctx, a.link, nodeID, workerctl.VerbBackendPrevious, req, previousBuildTimeout)
	if err != nil && a.link.waitExpired(err) {
		return nil, fmt.Errorf("%w (%s): %v", galleryop.ErrWorkerStillInstalling, a.link.describe(nodeID, workerctl.VerbBackendPrevious), err)
	}
	if err == nil {
		reply.Sanitize()
		a.dropStoppedReplicaRows(nodeID, "backend.previous", req.Backend, reply.StoppedProcessKeys, reply.ReportsStoppedProcesses)
	}
	return reply, err
}

var _ galleryop.PreviousBackends = (*DistributedBackendManager)(nil)

// PreviousBackends lists the previous builds the workers keep, one entry for
// each backend that at least one worker can roll back. Its nodes are every
// node the roll back cannot leave out silently: the ones that can, the ones
// that have the backend and cannot, with the reason, and the ones that do not
// answer, whose builds are not known.
func (d *DistributedBackendManager) PreviousBackends(ctx context.Context) ([]galleryop.KeptVersion, error) {
	all, err := d.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	var workers []BackendNode
	for _, n := range all {
		if !n.AwaitsApproval() && (n.NodeType == "" || n.NodeType == NodeTypeBackend) {
			workers = append(workers, n)
		}
	}
	replies := make([]*workerctl.BackendListReply, len(workers))
	var wg sync.WaitGroup
	for i, n := range workers {
		if n.Status != StatusHealthy {
			continue
		}
		wg.Go(func() {
			reply, err := d.adapter.ListBackends(n.ID)
			if err == nil && reply.Error != "" {
				err = errors.New(reply.Error)
			}
			if err != nil {
				xlog.Warn("Failed to list the previous builds on a worker", "node", n.Name, "error", err)
				return
			}
			replies[i] = reply
		})
	}
	wg.Wait()

	byName := map[string]*galleryop.KeptVersion{}
	for i, n := range workers {
		if replies[i] == nil {
			continue
		}
		for _, b := range replies[i].Backends {
			if b.Previous == nil {
				continue
			}
			v := previousVersionOf(b)
			k := byName[b.Name]
			if k == nil {
				byName[b.Name] = &galleryop.KeptVersion{Kind: galleryop.ChangeBackend, PreviousVersion: v}
				k = byName[b.Name]
			} else {
				k.Merge(v)
			}
			k.Nodes = append(k.Nodes, galleryop.KeptNode{NodeID: n.ID, NodeName: n.Name, State: galleryop.KeptReady,
				Current: v.Current, Version: v.Version, Size: v.Size, Held: v.Held})
		}
	}
	for i, n := range workers {
		for name, k := range byName {
			node := galleryop.KeptNode{NodeID: n.ID, NodeName: n.Name}
			if replies[i] == nil {
				node.State = galleryop.KeptUnreachable
			} else {
				at := slices.IndexFunc(replies[i].Backends, func(b workerctl.NodeBackendInfo) bool { return b.Name == name })
				if at < 0 || replies[i].Backends[at].Previous != nil {
					continue
				}
				b := replies[i].Backends[at]
				node.State, node.Current, node.Held = galleryop.KeptNone, cmp.Or(b.Version, b.Digest), b.Held
				if !replies[i].KeepsPrevious {
					node.State = galleryop.KeptOlderWorker
				}
			}
			k.Nodes = append(k.Nodes, node)
		}
	}
	out := make([]galleryop.KeptVersion, 0, len(byName))
	for _, k := range byName {
		slices.SortStableFunc(k.Nodes, func(a, b galleryop.KeptNode) int { return strings.Compare(a.NodeName, b.NodeName) })
		out = append(out, *k)
	}
	slices.SortFunc(out, func(a, b galleryop.KeptVersion) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func previousVersionOf(b workerctl.NodeBackendInfo) gallery.PreviousVersion {
	return gallery.PreviousVersion{Name: b.Name, Current: cmp.Or(b.Version, b.Digest), Version: cmp.Or(b.Previous.Version, b.Previous.Digest),
		ReplacedAt: b.Previous.ReplacedAt, ChangeID: b.Previous.ChangeID, Newer: b.Previous.Newer, Size: b.Previous.Size, Held: b.Held}
}

// RollBackBackend rolls a backend back on every worker that keeps a previous
// build of it, and returns a warning for each node it left as it is. Nothing
// is queued for a node that is away: a roll back that runs days later, when
// the node is back, would surprise everyone. The node keeps its version, and
// the updates show the difference.
func (d *DistributedBackendManager) RollBackBackend(ctx context.Context, op *galleryop.ManagementOp[gallery.GalleryBackend, any]) ([]string, error) {
	name := op.GalleryElementName
	if d.systemState.DisableBackendInstall {
		return nil, fmt.Errorf("%w: %s", gallery.ErrBackendInstallDisabled, name)
	}
	ready, warnings, err := d.previousTargets(ctx, name)
	if err != nil {
		return nil, err
	}
	// An update that still waits for a node would undo the roll back there.
	if err := d.registry.db.WithContext(ctx).Where("backend = ? AND op = ?", name, OpBackendUpgrade).Delete(&PendingBackendOp{}).Error; err != nil {
		return nil, fmt.Errorf("dropping the queued updates of %q: %w", name, err)
	}
	statuses := d.eachPrevious(ctx, ready, workerctl.BackendPreviousRequest{Backend: name, Action: workerctl.PreviousRollBack, OpID: op.ID})
	result := BackendOpResult{Nodes: statuses}
	if err := result.UpgradeErr(); err != nil {
		return warnings, err
	}
	for _, st := range statuses {
		if st.Status == galleryop.NodeStatusUnconfirmed {
			return warnings, fmt.Errorf("%w: %s", galleryop.ErrWorkerStillInstalling, summarizeRunningOnWorker(statuses))
		}
	}
	return warnings, nil
}

// previousTargets returns the nodes that keep a previous build of a backend,
// and a warning for each node that has the backend, or may have it, and does
// not.
func (d *DistributedBackendManager) previousTargets(ctx context.Context, name string) ([]galleryop.KeptNode, []string, error) {
	kept, err := d.keptBackend(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	var ready []galleryop.KeptNode
	var warnings []string
	for _, n := range kept.Nodes {
		switch n.State {
		case galleryop.KeptReady:
			ready = append(ready, n)
		case galleryop.KeptOlderWorker:
			warnings = append(warnings, fmt.Sprintf("%s: not rolled back, its worker is older than this server and kept no previous version", n.NodeName))
		case galleryop.KeptUnreachable:
			warnings = append(warnings, fmt.Sprintf("%s: not rolled back, the node did not answer", n.NodeName))
		default:
			warnings = append(warnings, fmt.Sprintf("%s: not rolled back, no previous version is kept there", n.NodeName))
		}
	}
	return ready, warnings, nil
}

// keptBackend is the entry of one backend in PreviousBackends.
func (d *DistributedBackendManager) keptBackend(ctx context.Context, name string) (galleryop.KeptVersion, error) {
	kept, err := d.PreviousBackends(ctx)
	if err != nil {
		return galleryop.KeptVersion{}, err
	}
	at := slices.IndexFunc(kept, func(k galleryop.KeptVersion) bool { return k.Name == name })
	if at < 0 {
		return galleryop.KeptVersion{}, gallery.WithUpgradeCode(gallery.UpgradeFailureNoPrevious, fmt.Errorf("backend %q: %w", name, gallery.ErrNoPreviousVersion))
	}
	return kept[at], nil
}

// eachPrevious sends one backend.previous request to each node and returns
// what each of them did, in the order of the nodes.
func (d *DistributedBackendManager) eachPrevious(ctx context.Context, targets []galleryop.KeptNode, req workerctl.BackendPreviousRequest) []NodeOpStatus {
	statuses := make([]NodeOpStatus, len(targets))
	sem := make(chan struct{}, d.fanOutLimit())
	var wg sync.WaitGroup
	for i, n := range targets {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			st := NodeOpStatus{NodeID: n.NodeID, NodeName: n.NodeName, Status: galleryop.NodeStatusSuccess}
			err := d.previousOnNode(ctx, n.NodeID, req)
			switch {
			case err == nil:
			case errors.Is(err, galleryop.ErrWorkerStillInstalling):
				st.Status, st.Error = galleryop.NodeStatusUnconfirmed, err.Error()
			default:
				st.err = gallery.WithUpgradeCode(gallery.UpgradeFailureUnknown, err)
				st.Status, st.Error, st.ErrorKey = galleryop.NodeStatusError, err.Error(), string(gallery.UpgradeCodeOf(st.err))
				if gallery.UpgradeRolledBack(err) {
					st.Status = galleryop.NodeStatusRolledBack
				}
			}
			if d.progressSink != nil && req.OpID != "" {
				d.progressSink.UpdateNodeProgress(req.OpID, n.NodeID, galleryop.NodeProgress{NodeID: n.NodeID, NodeName: n.NodeName,
					Status: st.Status, Error: st.Error, ErrorKey: st.ErrorKey})
			}
			statuses[i] = st
		})
	}
	wg.Wait()
	return statuses
}

func (d *DistributedBackendManager) previousOnNode(ctx context.Context, nodeID string, req workerctl.BackendPreviousRequest) error {
	control, ok := d.adapter.(PreviousBuildControl)
	if !ok {
		return errors.New("this frontend cannot reach the previous builds of its workers")
	}
	unlock, err := d.registry.backendOpLocks.lock(ctx, nodeID, req.Backend)
	if err != nil {
		return fmt.Errorf("waiting for the node: %w", err)
	}
	defer unlock()
	reply, err := control.BackendPrevious(ctx, nodeID, req)
	if err != nil {
		return err
	}
	return UpgradeReplyError(reply)
}

// ForgetPreviousBackend removes the previous build of a backend from every
// worker that keeps one. The error names the workers that did not answer: what
// they keep is not known, and it stays.
func (d *DistributedBackendManager) ForgetPreviousBackend(ctx context.Context, name string) error {
	kept, err := d.keptBackend(ctx, name)
	if err != nil {
		return err
	}
	var ready []galleryop.KeptNode
	var away []string
	for _, n := range kept.Nodes {
		switch n.State {
		case galleryop.KeptReady:
			ready = append(ready, n)
		case galleryop.KeptUnreachable:
			away = append(away, n.NodeName)
		}
	}
	if err := (BackendOpResult{Nodes: d.eachPrevious(ctx, ready, workerctl.BackendPreviousRequest{Backend: name, Action: workerctl.PreviousForget})}).Err(); err != nil {
		return err
	}
	if len(away) > 0 {
		return &galleryop.NodesAwayError{Nodes: away}
	}
	return nil
}

// ReleaseBackendHold ends the hold of a backend on every worker that has one.
func (d *DistributedBackendManager) ReleaseBackendHold(ctx context.Context, name string) error {
	installed, err := d.ListBackends()
	if err != nil {
		return err
	}
	b, ok := installed.Get(name)
	if !ok {
		return fmt.Errorf("backend %q: %w", name, gallery.ErrBackendNotFound)
	}
	var held []galleryop.KeptNode
	for _, n := range b.Nodes {
		if n.Held {
			held = append(held, galleryop.KeptNode{NodeID: n.NodeID, NodeName: n.NodeName})
		}
	}
	return BackendOpResult{Nodes: d.eachPrevious(ctx, held, workerctl.BackendPreviousRequest{Backend: name, Action: workerctl.PreviousRelease})}.Err()
}
