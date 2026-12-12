//go:build !linux

// SPDX-License-Identifier: MIT
package xsysinfo

// charDeviceNumber is unavailable without Linux device numbers. The DRM
// sysfs tree it is matched against does not exist elsewhere either.
func charDeviceNumber(path string) (string, bool) {
	return "", false
}
