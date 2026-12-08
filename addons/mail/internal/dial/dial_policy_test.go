// SPDX-License-Identifier: MIT
package dial

import (
	"net/netip"
	"testing"
)

// A private mail server is refused by default and allowed only when the host
// allowed private egress; the metadata and self addresses stay refused.
func TestGuardPrivatePolicy(t *testing.T) {
	private := netip.MustParseAddr("10.1.2.3")
	if err := New(Options{}).guard.AllowedAddr(private); err == nil {
		t.Fatal("a private address is allowed without AllowPrivate")
	}
	if err := New(Options{AllowPrivate: true}).guard.AllowedAddr(private); err != nil {
		t.Fatalf("a private address is refused with AllowPrivate: %v", err)
	}
	for _, a := range []netip.Addr{netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("127.0.0.1")} {
		if err := New(Options{AllowPrivate: true}).guard.AllowedAddr(a); err == nil {
			t.Fatalf("%s is allowed with AllowPrivate", a)
		}
	}
}
