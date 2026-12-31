package lineengine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CleanExecutable checks that p is an absolute path to a regular file and
// returns it cleaned. Engines are started from paths taken from model options
// or the environment, so a relative or non-file path is refused before it
// reaches exec.
func CleanExecutable(p string) (string, error) {
	if p == "" || !filepath.IsAbs(p) {
		return "", fmt.Errorf("%q is not an absolute path", p)
	}
	p = filepath.Clean(p)
	st, err := os.Stat(p) // #nosec G703 -- the path is absolute and cleaned above; only its type is read
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%q is not a regular file", p)
	}
	return p, nil
}

// SplitOptions turns "key:value" model options into a map. Keys and values
// are trimmed, a later option replaces an earlier one, and an option without
// ':' has an empty value. The values of the keys named in repeated are not put
// in the map; they are returned in order instead, for options that may be
// given more than once (such as env).
func SplitOptions(opts []string, repeated ...string) (kv map[string]string, many map[string][]string) {
	kv = map[string]string{}
	many = map[string][]string{}
	for _, o := range opts {
		k, v, _ := strings.Cut(o, ":")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		isRepeated := false
		for _, r := range repeated {
			if k == r {
				isRepeated = true
				break
			}
		}
		if isRepeated {
			many[k] = append(many[k], v)
			continue
		}
		kv[k] = v
	}
	return kv, many
}

// SplitArgs splits an option value into command line arguments on white space.
// There is no quoting: an argument cannot contain a space.
func SplitArgs(v string) []string { return strings.Fields(v) }

// PositiveDuration reads the Go duration in kv[key]. An absent or empty option
// gives def. A value that does not parse, or is not above zero, is an error
// that reads `bad <key> "<value>"`.
func PositiveDuration(kv map[string]string, key string, def time.Duration) (time.Duration, error) {
	v := kv[key]
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("bad %s %q", key, v)
	}
	return d, nil
}
