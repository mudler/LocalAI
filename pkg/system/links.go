package system

import (
	"errors"
	"io/fs"
	"path/filepath"
)

// ResolveLinks returns path with the symbolic links of its longest existing
// part resolved and the rest appended, so a folder that LocalAI has not made
// yet still resolves. A relative path is made absolute first.
//
// It is for folders whose owner refuses a link anywhere in the path: on
// Fedora Atomic desktops /home is a link to /var/home, and on macOS /var and
// /tmp are links into /private, so a folder in the home directory or a
// temporary folder would be refused on those systems. Resolving the path once,
// when LocalAI picks the folder, keeps that check: a link put in its place
// later is still refused.
//
// When a part that exists cannot be resolved, the clean absolute path is
// returned unchanged and the owner's own check decides.
func ResolveLinks(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var rest []string
	for cur := abs; ; cur = filepath.Dir(cur) {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				real = filepath.Join(real, rest[i])
			}
			return real, nil
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(cur) == cur {
			return abs, nil
		}
		rest = append(rest, filepath.Base(cur))
	}
}
