// SPDX-License-Identifier: MIT

package nodes

import (
	"context"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/xlog"
)

type liveMembership interface {
	ListLive(context.Context, time.Duration) ([]cluster.LiveInstance, error)
}

// StartLiveSync shares one batch per frontend at each UTC second. The bus
// can block or drop a batch without holding up inference or history writes.
func (r *NodeRegistry) StartLiveSync(ctx context.Context, bus messaging.Broadcaster, id string, members liveMembership) error {
	hub := r.Telemetry()
	hub.SetLivePeers(nil)
	if bus == nil || members == nil || id == "" {
		return fmt.Errorf("live throughput requires a broadcast bus and cluster membership")
	}
	sub, err := messaging.SubscribeJSON(bus, messaging.SubjectNodeLive, func(batch hosttelemetry.LiveBatch) {
		if batch.Origin != id {
			hub.MergeLive(batch)
		}
	})
	if err != nil {
		return fmt.Errorf("subscribing to %s: %w", messaging.SubjectNodeLive, err)
	}

	// Expect members even if no heartbeat has ever arrived from them. In
	// particular an older frontend must not silently lower the total.
	refresh := func() {
		lookup, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		list, err := members.ListLive(lookup, cluster.InstanceLiveness)
		if err != nil {
			hub.SetLivePeers(nil)
			xlog.Debug("Live worker throughput has no membership data", "error", err)
			return
		}
		peers := make([]string, 0, len(list))
		for _, instance := range list {
			if instance.ID != id {
				peers = append(peers, instance.ID)
			}
		}
		hub.SetLivePeers(peers)
	}
	refresh()
	go func() {
		ticker := time.NewTicker(cluster.InstanceHeartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refresh()
			}
		}
	}()
	go func() {
		defer func() {
			if err := sub.Unsubscribe(); err != nil {
				xlog.Debug("Failed to unsubscribe from live worker throughput", "error", err)
			}
		}()
		for {
			// Re-align after a delayed publish. A skipped second stays unknown.
			next := time.Now().Truncate(time.Second).Add(time.Second + 50*time.Millisecond)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Until(next)):
				if err := bus.Publish(messaging.SubjectNodeLive, hub.LiveBatch(id)); err != nil {
					xlog.Debug("Failed to publish live worker throughput", "error", err)
				}
			}
		}
	}()
	return nil
}
