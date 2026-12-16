package localaitools

import "sort"

// FirstPreferLoaded returns the model a tool uses when nothing names one: the
// first of names, by name, that is loaded; with none loaded, the first by name.
// A loaded model answers at once, while any other may take minutes to start or
// fail to start. An empty or nil loaded set gives the plain first by name, so a
// caller that cannot read the loaded state keeps the old order. It returns ""
// when names is empty. The slice is not changed.
func FirstPreferLoaded(names []string, loaded map[string]bool) string {
	if len(names) == 0 {
		return ""
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	for _, n := range sorted {
		if loaded[n] {
			return n
		}
	}
	return sorted[0]
}
