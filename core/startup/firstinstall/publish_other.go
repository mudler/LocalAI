// SPDX-License-Identifier: MIT
//go:build !linux && !darwin && !windows

package firstinstall

import "os"

// Without an exclusive directory rename, there is no safe freshness signal.
func publish(stage, data string) error        { return os.ErrInvalid }
func ownedDirectory(string, os.FileInfo) bool { return false }
