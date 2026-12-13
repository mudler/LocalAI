// SPDX-License-Identifier: MIT

package sharedbase

// Support is what a backend can do with shared trees.
type Support struct {
	// Able says the backend can share and was verified on real machines. A
	// backend that is not able copies the files whatever the choice is.
	Able bool
	// ByDefault says it shares when the administrator never chose.
	ByDefault bool
}

// Policy is the support of each backend, by its name. A backend that is not in
// it cannot share.
type Policy map[string]Support

// Backends is the policy of this release. KVM (Cloud Hypervisor) is not
// verified, and the host backend has no sandbox to give a layer to: neither is
// listed. To make sharing the default of a backend, set ByDefault; a saved
// choice of an administrator, off too, stays in force.
func Backends() Policy {
	return Policy{
		"gvisor": {Able: true},
		"vz":     {Able: true},
	}
}

// On says whether a new sandbox of backend shares. choice is what the
// administrator saved, nil when they never chose.
func (p Policy) On(choice *bool, backend string) bool {
	s := p[backend]
	switch {
	case !s.Able:
		return false
	case choice != nil:
		return *choice
	}
	return s.ByDefault
}
