// SPDX-License-Identifier: MIT
package contract

// The incognito levels a host puts in Request.Privacy. The names are the
// ones the host uses for the level of a request. An empty value is a request
// with no incognito promise.
const (
	// PrivacyMemoryOff keeps the call away from long-term memory. An add-on
	// may still keep the content the person asked for.
	PrivacyMemoryOff = "memory-off"
	// PrivacyZeroRetention is a call of which nothing may be kept: the add-on
	// must not write its content to a store, a file or a log.
	PrivacyZeroRetention = "zero-retention"
)

// PrivacyFeatureLevel is the feature level from which a host sends
// Request.Privacy. A host does not send the field to an add-on that declares
// a lower level, because the strict reader of an older SDK refuses a request
// with an unknown field.
const PrivacyFeatureLevel uint64 = 15

// ValidPrivacy reports whether p is a level a request may carry.
func ValidPrivacy(p string) bool {
	switch p {
	case "", PrivacyMemoryOff, PrivacyZeroRetention:
		return true
	}
	return false
}

// KeepsContent reports whether the add-on may keep the content of the call:
// a new or changed record, a history entry, a copy of a file. It is false for
// a zero-retention call, and the add-on then skips the write. Deleting is
// always allowed. A value that is not a known level keeps nothing, so a
// level added later is never read as permission.
func (r Request) KeepsContent() bool {
	return r.Privacy == "" || r.Privacy == PrivacyMemoryOff
}
