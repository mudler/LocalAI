// SPDX-License-Identifier: MIT
package contract

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// CredentialHostsFeatureLevel is the feature level of
// capabilities.credentialHosts.
const CredentialHostsFeatureLevel uint64 = 17

// MaxCredentialHosts bounds the registry hosts an add-on may name.
const MaxCredentialHosts = 32

// CredentialSetOp is the host operation that writes a registry credential.
const CredentialSetOp = "credentials.set"

var credentialHostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// NormalizeCredentialHost returns host or host:port in lower case without the
// default https port, and false for anything that is not exactly that. It only
// changes the spelling: a name is never shortened, because that would allow
// more hosts than the writer named. The default port goes because a
// credential rule matches "host" and "host:443" as one place.
func NormalizeCredentialHost(in string) (string, bool) {
	// Checked before lower-casing, which maps some non-ASCII letters to ASCII.
	if in == "" || len(in) > 260 || strings.ContainsFunc(in, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
		return "", false
	}
	host, port := strings.ToLower(in), ""
	if rest, ok := strings.CutPrefix(host, "["); ok {
		addr, after, closed := strings.Cut(rest, "]")
		ip, err := netip.ParseAddr(addr)
		if !closed || err != nil || !ip.Is6() || ip.Zone() != "" {
			return "", false
		}
		if after != "" {
			p, ok := strings.CutPrefix(after, ":")
			if !ok || !validHostPort(p) {
				return "", false
			}
			port = ":" + p
		}
		return "[" + ip.String() + "]" + dropDefaultPort(port), true
	}
	if h, p, ok := strings.Cut(host, ":"); ok {
		if !validHostPort(p) {
			return "", false
		}
		host, port = h, ":"+p
	}
	if len(host) > 253 {
		return "", false
	}
	labels := strings.Split(host, ".")
	for _, l := range labels {
		if !credentialHostLabel.MatchString(l) {
			return "", false
		}
	}
	// A name that ends in a number is read as an address by resolvers, so it
	// must be a complete one.
	// Digits alone count too: "09" is no number in base 0, but reads as one.
	last := labels[len(labels)-1]
	if _, err := strconv.ParseUint(last, 0, 64); err == nil || strings.Trim(last, "0123456789") == "" {
		if ip, err := netip.ParseAddr(host); err != nil || !ip.Is4() {
			return "", false
		}
	}
	return host + dropDefaultPort(port), true
}

func dropDefaultPort(port string) string {
	if port == ":443" {
		return ""
	}
	return port
}

func validHostPort(p string) bool {
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == p
}

// validateCredentialHosts holds capabilities.credentialHosts to the one
// normalised spelling, so the dialog shows exactly what is granted.
func (m Manifest) validateCredentialHosts() error {
	hosts := m.Capabilities.CredentialHosts
	if len(hosts) == 0 {
		return nil
	}
	if len(hosts) > MaxCredentialHosts {
		return fmt.Errorf("too many credential hosts")
	}
	ops := m.Capabilities.HostOperations
	if ops == nil || !slices.ContainsFunc(CredentialSetOps, func(op string) bool {
		return slices.Contains(ops.Required, op) || slices.Contains(ops.Optional, op)
	}) {
		return fmt.Errorf("credential hosts need the %s or %s host operation", CredentialSetOp, OpP2PRelayCredentialSet)
	}
	for i, h := range hosts {
		// The value is not echoed: a pasted URL may hold a password.
		if n, ok := NormalizeCredentialHost(h); !ok || n != h || slices.Contains(hosts[:i], h) {
			return fmt.Errorf("credential hosts must be distinct lower-case host or host:port names, without scheme, path, wildcard, user or default port")
		}
	}
	return nil
}
