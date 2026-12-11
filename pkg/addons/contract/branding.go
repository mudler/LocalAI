// SPDX-License-Identifier: MIT
package contract

// OpBrandingSet is the one host operation whose request may be larger than
// the payload limit: it carries images.
const OpBrandingSet = "branding.set"

// BrandingRequestBytes bounds a branding.set request: three images of 5 MiB
// in base64 and the text beside them.
const BrandingRequestBytes int64 = 3*((5<<20+2)/3*4) + 64<<10

// HostRequestLimit is the largest request of op, where payload is the limit of
// every other operation.
func HostRequestLimit(op string, payload int64) int64 {
	if op == OpBrandingSet {
		return max(payload, BrandingRequestBytes)
	}
	return payload
}

// UserLimitFeatureLevel is the feature level of the operations that set the
// most accounts the server allows. It adds no manifest field. An add-on that
// cannot work without them declares the level, so an older host refuses to
// install it.
const UserLimitFeatureLevel uint64 = 32

// The operations that set the most accounts the server allows.
const (
	OpUsersLimitSet    = "users.limit.set"
	OpUsersLimitClear  = "users.limit.clear"
	OpUsersLimitStatus = "users.limit.status"
)
