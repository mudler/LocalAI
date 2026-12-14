//go:build !unix

package blob

import "os"

// ownedByUs cannot tell here; the folder is below the folders of the user.
func ownedByUs(os.FileInfo) bool { return true }

// private cannot tell here: the mode bits say nothing about other users.
func private(os.FileInfo) bool { return true }
