package collectors

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Reserved is a directory that a collector must never overlap, with the name
// that an error message gives it.
type Reserved struct {
	// Name says what the directory is, for example "models path".
	Name string
	Path string
	// OuterOK lets the collector directory lie inside this one. A user's
	// home directory and the file system root hold everything, so a
	// collector directory below them is normal; one that is, or contains,
	// them is not.
	OuterOK bool
}

// ReservedHome returns the entries for the home directory of the user and the
// file system root. The home entry is left out when it cannot be found.
func ReservedHome() []Reserved {
	out := []Reserved{{Name: "file system root", Path: string(os.PathSeparator), OuterOK: true}}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = append([]Reserved{{Name: "home directory", Path: home, OuterOK: true}}, out...)
	}
	return out
}

// CheckNoOverlap returns an error when dir is, contains, or lies inside one of
// the reserved directories. A collector deletes whatever old files it finds
// below its directory, so a directory that holds models, data or settings must
// never be one. The check compares the paths as written and with their
// symbolic links resolved, because a link can make two names one directory.
// Entries with an empty path are ignored.
func CheckNoOverlap(dir string, reserved ...Reserved) error {
	if dir == "" {
		return nil
	}
	for _, r := range reserved {
		if r.Path == "" {
			continue
		}
		for _, pair := range [][2]string{
			{filepath.Clean(dir), filepath.Clean(r.Path)},
			{resolveExisting(dir), resolveExisting(r.Path)},
		} {
			if rel := relation(pair[0], pair[1]); rel != "" && !(rel == "inside" && r.OuterOK) {
				return fmt.Errorf("the directory %q %s the %s %q", dir, rel, r.Name, r.Path)
			}
		}
	}
	return nil
}

// relation says how a relates to b: "is" when they are the same directory,
// "contains" when b is below a, "lies inside" when a is below b, and "" when
// they are apart.
func relation(a, b string) string {
	switch {
	case a == b:
		return "is"
	case below(b, a):
		return "contains"
	case below(a, b):
		return "inside"
	}
	return ""
}

// below reports whether child is a path below parent.
func below(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveExisting resolves the symbolic links of the longest part of p that
// exists and appends the rest, so a directory that is not created yet still
// resolves.
func resolveExisting(p string) string {
	p = filepath.Clean(p)
	var rest []string
	for cur := p; ; cur = filepath.Dir(cur) {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				real = filepath.Join(real, rest[i])
			}
			return real
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(cur) == cur {
			return p
		}
		rest = append(rest, filepath.Base(cur))
	}
}
