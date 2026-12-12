package p2prelay

import (
	"errors"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/p2prelay/relaytoken"
)

// tenantInfo is what the gate knows about an enrolled admin in memory.
type tenantInfo struct {
	Tenant  string
	Expires time.Time
}

// enrol makes p an admin until c.Expires, in the tenant c.Tenant, with the
// quotas of c. Each enrolled peer is its own admin with its own set, exactly
// like a claimed admin: the tenant only groups admins for quotas and the deny
// list, and a circuit still needs one admin that vouches for both ends. A
// second enrolment replaces the expiry and the quotas and keeps the members
// and the passes.
func (g *gate) enrol(p peer.ID, c relaytoken.Claims, now time.Time) error {
	if !g.token {
		return errNotTokenMode
	}
	if c.Tenant == "" {
		return errors.New("p2prelay: enrolment without a tenant")
	}
	if g.denied(c.Tenant) {
		return errors.New("p2prelay: tenant is denied")
	}
	if c.MaxMembers < 0 || c.MaxPasses < 0 || c.MaxCircuits < 0 || c.RateBPS < 0 {
		return errors.New("p2prelay: enrolment with a negative quota")
	}
	if !now.Before(c.Expires) {
		return errors.New("p2prelay: enrolment already expired")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.operators[p] {
		return errors.New("p2prelay: an operator needs no enrolment")
	}
	if _, enrolled := g.tenants[p]; g.admins[p] && !enrolled {
		return errors.New("p2prelay: peer is an admin already")
	}
	key := p.String()
	// As in apply, the change goes to a copy that replaces the set only after
	// the state is saved.
	orig := g.st.Admins[key]
	set := orig.clone()
	exp := c.Expires
	set.Tenant, set.Expires = c.Tenant, &exp
	set.MaxMembers, set.MaxPasses, set.MaxCircuits, set.RateBPS = c.MaxMembers, c.MaxPasses, c.MaxCircuits, c.RateBPS
	set.Updated = now
	g.st.Admins[key] = set
	if err := g.save(); err != nil {
		if orig == nil {
			delete(g.st.Admins, key)
		} else {
			g.st.Admins[key] = orig
		}
		return err
	}
	g.admins[p] = true
	g.tenants[p] = tenantInfo{Tenant: c.Tenant, Expires: c.Expires}
	g.reindex()
	xlog.Info("relay: enrolled", "admin", p, "tenant", c.Tenant, "expires", c.Expires)
	return nil
}

// tenantOf returns the tenant and the expiry of an enrolled admin.
func (g *gate) tenantOf(admin peer.ID) (string, time.Time, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	t, ok := g.tenants[admin]
	if !ok || !g.admins[admin] {
		return "", time.Time{}, false
	}
	return t.Tenant, t.Expires, true
}

// denied reports whether the tenant is on the deny list.
func (g *gate) denied(tenant string) bool {
	return g.deniedSet()[tenant]
}

func (g *gate) deniedSet() map[string]bool {
	if g.deny == nil {
		return nil
	}
	return g.deny()
}
