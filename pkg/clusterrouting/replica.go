// Package clusterrouting holds the transport-agnostic replica selection policy
// of the distributed mode (core/services/nodes). It deliberately depends on
// nothing heavier than the standard library so any transport can import it
// without pulling in a database driver or message bus.
package clusterrouting

import "time"

// ReplicaCandidate is the minimum view of a loaded model replica needed to
// apply the routing policy. It is intentionally decoupled from any storage
// model (gorm rows on the NATS side) so the same picker runs against fresh DB
// rows or an in-memory snapshot.
type ReplicaCandidate struct {
	NodeID        string
	Address       string
	ReplicaIndex  int
	InFlight      int
	LastUsed      time.Time
	AvailableVRAM uint64
	// Weight is the operator-set node weight. 0 (unset) counts as
	// DefaultWeight, so callers that do not fill it keep the plain order.
	Weight int
}

// DefaultWeight is the node weight of an operator that set none.
const DefaultWeight = 100

func (c *ReplicaCandidate) weight() int64 {
	if c.Weight < 1 {
		return DefaultWeight
	}
	return int64(c.Weight)
}

// PickBestReplica is the single source of truth for which loaded replica of a
// model serves the next request.
//
// Policy (ordered tiers, first non-tie wins):
//  1. Least (in_flight + 1) / node weight wins: primary load-balancing signal.
//     With equal weights (the default) this is plain least in-flight.
//  2. Oldest last_used wins: round-robin between equally-loaded replicas.
//     Every successful pick refreshes last_used (in the NATS
//     FindAndLockNodeWithModel transaction and in TouchNodeModel on cache
//     hits), so the "oldest" tier naturally rotates through the candidate set
//     without a separate cursor.
//  3. Largest available_vram wins: cold-start tiebreaker for replicas that
//     have never been picked (identical last_used).
//
// The NATS SQL ORDER BY in FindAndLockNodeWithModel (registry.go) MUST mirror
// this function; registry_test.go's "agrees with PickBestReplica on a seeded
// dataset (policy mirror)" spec asserts both sides agree on a representative
// dataset and fails fast if they drift.
//
// Returns nil when the candidate list is empty. Does not allocate.
func PickBestReplica(candidates []ReplicaCandidate) *ReplicaCandidate {
	if len(candidates) == 0 {
		return nil
	}
	best := &candidates[0]
	for i := 1; i < len(candidates); i++ {
		c := &candidates[i]
		if betterReplica(c, best) {
			best = c
		}
	}
	return best
}

// betterReplica reports whether candidate a is preferred over candidate b
// under the policy documented on PickBestReplica.
func betterReplica(a, b *ReplicaCandidate) bool {
	// Cross-multiplied (in_flight+1)/weight comparison; no division.
	la := int64(a.InFlight+1) * b.weight()
	lb := int64(b.InFlight+1) * a.weight()
	if la != lb {
		return la < lb
	}
	if !a.LastUsed.Equal(b.LastUsed) {
		return a.LastUsed.Before(b.LastUsed)
	}
	return a.AvailableVRAM > b.AvailableVRAM
}
