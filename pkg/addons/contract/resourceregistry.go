// SPDX-License-Identifier: MIT
package contract

import (
	"unicode/utf8"
)

// The host operations that let an add-on make the host know a resource that
// the add-on keeps itself, and forget it again (AgentScopeFeatureLevel). A
// registered resource is one the person may then give to a saved agent, like a
// resource made through the add-on's create tool.
const (
	ResourceRegisterOp = "resources.register"
	ResourceReleaseOp  = "resources.release"
)

// MaxRegisterKey bounds RegisterResourceRequest.Key, in bytes.
const MaxRegisterKey = 128

// RegisterResourceRequest is the argument object of ResourceRegisterOp. Key is
// the add-on's own stable name for the thing, such as its own ID. The host
// derives the resource ID from it, the person of the live request and the
// add-on, so a repeat of the call names the same resource.
type RegisterResourceRequest struct {
	Key string `json:"key"`
}

// RegisterResourceResult is the result of ResourceRegisterOp. Created is false
// when the key was registered before.
type RegisterResourceResult struct {
	ResourceID string `json:"resourceId"`
	Created    bool   `json:"created"`
}

// ReleaseResourceRequest is the argument object of ResourceReleaseOp.
type ReleaseResourceRequest struct {
	ResourceID string `json:"resourceId"`
}

// ReleaseResourceResult is the result of ResourceReleaseOp. Released is false
// when the host has no such resource of the person: it never says whether
// another person has it.
type ReleaseResourceResult struct {
	Released bool `json:"released"`
}

// ValidRegisterKey reports whether key can be registered: 1 to
// MaxRegisterKey bytes of printable text.
func ValidRegisterKey(key string) bool {
	if key == "" || len(key) > MaxRegisterKey || !utf8.ValidString(key) {
		return false
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
