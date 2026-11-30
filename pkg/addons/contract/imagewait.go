// SPDX-License-Identifier: MIT
package contract

// ImageWaitTool reads a snapshot of one execution operation, not a profile's
// background pull. Providers opt in by declaring this UI-only read tool.
const ImageWaitTool = "image-wait"

// ImageWait is display-only. The host fills Title from its verified manifest.
// A nil Percent means that the image size is not yet known.
type ImageWait struct {
	Profile string `json:"profile"`
	Title   string `json:"-"`
	Percent *int   `json:"percent,omitempty"`
}
