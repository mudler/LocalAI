// SPDX-License-Identifier: MIT
package zipformat

import (
	"archive/zip"
	"path"
	"strings"
)

// MaxRatio is the largest expanded to compressed ratio of an entry above
// RatioFloor bytes. A real executable compresses far less than this.
const (
	MaxRatio   = 200
	RatioFloor = 1 << 20
)

// CleanName returns the path of a zip entry without a trailing slash, and
// reports whether it is a plain relative path that stays inside the folder it
// is read into on every operating system. Every reader of a zip that an
// outsider made applies it before it looks at anything else.
func CleanName(f *zip.File) (string, bool) {
	n := strings.TrimSuffix(f.Name, "/")
	if n == "" || n == "." || path.Clean(n) != n || strings.HasPrefix(n, "/") || n == ".." || strings.HasPrefix(n, "../") || strings.ContainsAny(n, "\\:\x00") || f.NonUTF8 && strings.ToValidUTF8(f.Name, "") != f.Name {
		return "", false
	}
	return n, true
}

// OverRatio reports whether an entry declares to expand far more than real
// content does.
func OverRatio(f *zip.File) bool {
	return f.UncompressedSize64 > RatioFloor && f.UncompressedSize64 > MaxRatio*f.CompressedSize64
}
