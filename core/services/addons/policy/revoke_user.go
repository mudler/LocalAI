// SPDX-License-Identifier: MIT
package policy

import (
	"context"
	"time"
)

// addonGate is the gate of the runs that AdmitAddon admitted for an add-on.
// Those runs name no resource, so no resource gate lists them. Its writer
// slot is not used.
func (p *Policy) addonGate(addonID string) *gate {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.addonGates == nil {
		p.addonGates = map[string]*gate{}
	}
	g, ok := p.addonGates[addonID]
	if !ok {
		g = &gate{active: map[*admitted]struct{}{}, writer: make(chan struct{}, 1)}
		p.addonGates[addonID] = g
	}
	return g
}

// CancelUser stops the work of the add-on that the user runs now: the runs
// of AdmitAddon and the resource runs of Admit, on every resource of the
// add-on, the resources of other people included. Work of other users goes
// on. It waits for the cancelled work like a grant revocation does, and
// reports ErrDrainPending when that did not end in the bound.
//
// Call it after the user's access to the add-on was taken away. An admission
// is listed before it asks the access check, so an admission that is not
// listed yet when CancelUser looks reads the stored refusal.
func (p *Policy) CancelUser(ctx context.Context, userID, addonID string) error {
	if userID == "" || addonID == "" {
		return ErrForbidden
	}
	var victims []*admitted
	stop := func(g *gate) {
		g.mu.Lock()
		defer g.mu.Unlock()
		for a := range g.active {
			if a.user == userID {
				a.cancel()
				victims = append(victims, a)
			}
		}
	}
	stop(p.addonGate(addonID))
	for _, id := range p.store.resourcesOf(addonID) {
		stop(p.gate(id))
	}
	timer := time.NewTimer(p.opts.DrainTimeout)
	defer timer.Stop()
	for _, a := range victims {
		select {
		case <-a.done:
		case <-timer.C:
			return ErrDrainPending
		case <-ctx.Done():
			return ErrDrainPending
		}
	}
	return nil
}
