// SPDX-License-Identifier: MIT
package hostgrants

import (
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Privileged reports whether op controls the instance itself. Such an
// operation is granted by the deployment only to the package its preinstall
// entry names, or by an administrator in person, and never by blanket approval.
func Privileged(op string) bool { return hostops.Privileged(op) }

// deploymentApplies reports whether the floor's grants of op reach the package
// being evaluated. An add-on ID alone does not say who made a package, so a
// privileged operation needs the identity of the preinstall entry too.
func (f Floor) deploymentApplies(c Context, addonID, op string) bool {
	return !Privileged(op) || f.bound(c, addonID)
}

// bound reports whether the package is the one of the preinstall entry.
func (f Floor) bound(c Context, addonID string) bool {
	return c.Package != "" && c.Package == f.Bound[addonID]
}

// ApprovedCredentialHosts returns the hosts approved for the package of this
// grant key, and none for any other.
func (g AddonGrants) ApprovedCredentialHosts(key string) []string {
	if key == "" || g.CredentialKey != key {
		return nil
	}
	return slices.Clone(g.CredentialHosts)
}

// CredentialHostsFor is ApprovedCredentialHosts for hosts that an operation
// in flight approves: until it completes, and if it never does, the hosts
// approved before it count. completed nil treats it as completed.
func (g AddonGrants) CredentialHostsFor(key string, completed func(string) bool) []string {
	if g.CredentialOperationID != "" && completed != nil && !completed(g.CredentialOperationID) {
		return g.withPreviousCredentials().ApprovedCredentialHosts(key)
	}
	return g.ApprovedCredentialHosts(key)
}

// withPreviousCredentials undoes a pending approval of hosts.
func (g AddonGrants) withPreviousCredentials() AddonGrants {
	g.CredentialHosts, g.CredentialKey = nil, ""
	if p := g.CredentialPrevious; p != nil {
		g.CredentialHosts, g.CredentialKey = slices.Clone(p.Hosts), p.Key
	}
	g.CredentialOperationID, g.CredentialPrevious = "", nil
	return g
}

// CredentialScope says for which hosts the package of c may set registry
// credentials, or the token of a relay (contract.CredentialSetOps). A deployment that lists hosts for the add-on decides them for
// the package it binds. Otherwise they are those a person approved for this
// package that its manifest still asks for, and none under a locked UI.
func (f Floor) CredentialScope(doc Snapshot, c Context, addonID string) hostops.CredentialScope {
	if c.Key == "" {
		return hostops.CredentialScope{}
	}
	out := hostops.CredentialScope{Key: c.Key}
	// A deployment that grants any of the operations names the hosts of it.
	granted := slices.ContainsFunc(contract.CredentialSetOps, func(op string) bool {
		denied, _ := f.Denied(doc, addonID, op)
		return !denied && f.floorGrants(addonID, op)
	})
	if granted && f.bound(c, addonID) {
		out.Deployment = true
		if hosts := f.CredentialHosts[addonID]; len(hosts) > 0 {
			out.Hosts = slices.Clone(hosts)
			return out
		}
	}
	entry, ok := doc.Grants[addonID]
	if !ok || f.UILocked || c.Identity == "" || entry.Identity != c.Identity {
		return out
	}
	for _, h := range entry.CredentialHostsFor(c.Key, c.Completed) {
		if slices.Contains(strings.Fields(c.CredentialHosts), h) {
			out.Hosts = append(out.Hosts, h)
		}
	}
	return out
}

// deploymentEntitles reports whether any floor prefix of the add-on can still
// grant something to the package.
func (f Floor) deploymentEntitles(c Context, addonID string) bool {
	for _, p := range f.Grants[addonID] {
		if f.deploymentApplies(c, addonID, p) {
			return true
		}
	}
	return false
}

// validCredentialHost accepts the normalised host or host:port form that the
// preinstall file produces: no scheme, path, user, wildcard or upper case.
func validCredentialHost(h string) bool {
	return h != "" && validText(h) && h == strings.ToLower(h) && !strings.ContainsAny(h, " /\\@*?#")
}
