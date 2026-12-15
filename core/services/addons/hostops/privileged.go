// SPDX-License-Identifier: MIT
package hostops

import (
	"slices"
	"strings"
)

// privilegedPrefixes name the operations that control the instance itself.
// They need more than an add-on ID to be granted: see hostgrants.Floor.Decide.
var privilegedPrefixes = []string{"system.", "models.recommend", "models.install", "models.status", "backends.",
	"settings.updates.", "credentials.", "branding.", "setup.", "users.limit.", "p2p."}

// Privileged reports whether op, an operation name or a grant prefix, falls
// wholly under the privileged names.
func Privileged(op string) bool {
	for _, p := range privilegedPrefixes {
		if strings.HasPrefix(op, p) {
			return true
		}
	}
	return false
}

// Package is what privileged grants know of the package that asks. An empty
// field matches nothing.
type Package struct {
	// Library is the exact signer identity a deployment grant is bound to.
	Library string
	// Key names what a person approved: the library and its signer policy, or
	// for an unsigned package its very bytes. A stored grant is bound to it.
	Key string
	// CredentialHosts are the registry hosts the manifest asks to set
	// credentials for, joined with spaces so that a Package stays comparable.
	CredentialHosts string
}

// CredentialScope says for which hosts a package may set registry
// credentials. The zero value allows none.
type CredentialScope struct {
	// Key is the grant key of the package; a credential it sets is bound to it.
	Key   string
	Hosts []string
	// Deployment is set when the deployment grants the operation to the
	// package, so no approval of a person is what limits it.
	Deployment bool
}

// CredentialScoper is an Authority that knows the credential hosts.
type CredentialScoper interface {
	CredentialScope(addonID string) CredentialScope
}

// CredentialScopeOf asks a for the scope. An Authority that cannot say allows
// no host.
func CredentialScopeOf(a Authority, addonID string) CredentialScope {
	if s, ok := a.(CredentialScoper); ok {
		return s.CredentialScope(addonID)
	}
	return CredentialScope{}
}

// VisiblePrefixes splits the granted prefixes of a package that is not bound
// into those to list as they are and the operations to list instead: a prefix
// such as "models." would otherwise show operations that Allows refuses.
func VisiblePrefixes(prefixes []string, bound bool) (keep, operations []string) {
	for _, p := range prefixes {
		overlaps := slices.ContainsFunc(privilegedPrefixes, func(q string) bool {
			return strings.HasPrefix(p, q) || strings.HasPrefix(q, p)
		})
		if bound || !overlaps {
			keep = append(keep, p)
			continue
		}
		for _, op := range SupportedOperations() {
			if strings.HasPrefix(op, p) && !Privileged(op) {
				operations = append(operations, op)
			}
		}
	}
	return keep, operations
}

// PackageScoped is an Authority that can answer for one package of an add-on.
// Privileged grants follow the package that runs, which during an install or
// upgrade is not the one the journal records.
type PackageScoped interface {
	// ForPackage returns the Authority of this package.
	ForPackage(p Package) Authority
}

// ForPackage scopes a to a package, when a depends on the package at all.
func ForPackage(a Authority, p Package) Authority {
	if s, ok := a.(PackageScoped); ok {
		return s.ForPackage(p)
	}
	return a
}

// PendingScoped is an Authority that can answer as it will once a lifecycle
// operation in flight has completed, for the package that operation installs.
type PendingScoped interface {
	ForPending(operationID, identity string) Authority
}

// ForPending is ForPackage's counterpart for an operation in flight.
func ForPending(a Authority, operationID, identity string) Authority {
	if s, ok := a.(PendingScoped); ok {
		return s.ForPending(operationID, identity)
	}
	return a
}
