// SPDX-License-Identifier: MIT
package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// ImageProfile is a profile an administrator added, with the image its
// sandboxes run. Unlike an ExecutionProfile it names an image, so it travels
// only from the host to the add-on, in an ExecutionCall.
type ImageProfile struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Image is a reference ValidImageRef accepts.
	Image string `json:"image"`
	// CPUs, MemoryMiB and DiskMiB are the limits of one sandbox. Zero means
	// the provider's default.
	CPUs      int `json:"cpus,omitempty"`
	MemoryMiB int `json:"memoryMiB,omitempty"`
	DiskMiB   int `json:"diskMiB,omitempty"`
	// Tools are the tools of the base profile, then those the administrator
	// named.
	Tools []string `json:"tools"`
}

// CustomProfiles is what the host tells the add-on about the profiles an
// administrator added.
type CustomProfiles struct {
	// Selected is set when the profile of the call is a custom one.
	Selected *ImageProfile `json:"selected,omitempty"`
	// Live is every custom profile ID that exists now.
	Live []string `json:"live"`
}

var imageRefShape = regexp.MustCompile(`^[A-Za-z0-9._/:-]+@sha256:[0-9a-f]{64}$`)

// ValidImageRef says whether ref names a registry image by digest. A tag can
// move, so it is refused.
func ValidImageRef(ref string) bool {
	// These prefixes name local sources, not registry images, and have the
	// shape of a repository name.
	return imageRefShape.MatchString(ref) &&
		!strings.HasPrefix(ref, "oci-layout:") && !strings.HasPrefix(ref, "overlay:")
}

// ImageRev is a short name for one image reference, which changes when the
// reference does.
func ImageRev(image string) string {
	sum := sha256.Sum256([]byte(image))
	return hex.EncodeToString(sum[:8])
}
