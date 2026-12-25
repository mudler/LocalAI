package application

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/services/diskalert"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/xlog"
)

// diskAlertEmitter writes the inbox items about the disk of the nodes, for the
// administrators.
func (a *Application) diskAlertEmitter() *diskalert.Emitter {
	return &diskalert.Emitter{
		Inbox:  a.Notifier,
		Admins: a.updateAdmins,
		Settings: func() diskalert.Settings {
			c := a.applicationConfig.PromptCache
			return diskalert.Settings{ReclaimOn: !c.ReclaimDisabled, DryRun: c.ReclaimDryRun, LowFreeMiB: c.LowFreeMiB, CriticalFreeMiB: c.CriticalFreeMiB}
		},
	}
}

// watchPromptCacheDisk looks at the state of the disk prompt cache of every
// node as often as the nodes sweep, and tells the administrators of a node
// that paused, switched off or recovered. Every frontend runs it: the items
// are keyed by the change, so the same change is written once.
func (a *Application) watchPromptCacheDisk(ctx context.Context) {
	em := a.diskAlertEmitter()
	go func() {
		t := time.NewTicker(promptcachesvc.SweepInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			cctx, cancel := context.WithTimeout(ctx, time.Minute)
			reports, err := a.PromptCacheNodes().Usage(cctx)
			cancel()
			if err != nil {
				xlog.Debug("disk prompt cache alerts: could not read the nodes", "error", err)
				continue
			}
			nodes := make([]diskalert.Node, 0, len(reports))
			for _, r := range reports {
				if r.Error == "" && r.Enabled {
					nodes = append(nodes, diskalert.Node{Name: r.Node, ID: r.NodeID, Status: r.Status, CanReclaim: r.CanReclaim})
				}
			}
			if err := em.Observe(ctx, nodes); err != nil {
				xlog.Warn("disk prompt cache alerts: could not write the notifications", "error", err)
			}
		}
	}()
}
