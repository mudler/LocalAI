// SPDX-License-Identifier: MIT
package policy

import "github.com/mudler/LocalAI/pkg/addons/contract"

type createProgressKey struct {
	actor      contract.Actor
	addon      string
	generation uint64
	proposal   string
}

// Only the owner knows the reserved ID. Retain the binding for the duration
// of the provider call, not the lifetime of the durable proposal or receipt.
func (b *Broker) trackCreateProgress(a contract.Actor, r *proposalRecord) func() {
	key := createProgressKey{a, r.AddonID, r.Generation, r.ID}
	op := r.wireOperation()
	b.createProgress.Store(key, op)
	return func() { b.createProgress.CompareAndDelete(key, op) }
}

func (g gatewayBroker) CreateProgressOperation(a contract.Actor, addon string, generation uint64, id string) (string, bool) {
	op, ok := g.b.createProgress.Load(createProgressKey{a, addon, generation, id})
	if !ok {
		return "", false
	}
	return op.(string), true
}
