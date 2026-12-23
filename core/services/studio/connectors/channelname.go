package connectors

import "strings"

// ChannelName is how a channel is shown, wherever its name came from: the
// person may have typed the mark, and a platform leaves it out. A quoted name,
// which is one that strangers chose, stays as it is, and so does no name.
func ChannelName(name string) string {
	if name == "" || strings.HasPrefix(name, "#") || strings.HasPrefix(name, "\u201c") {
		return name
	}
	return "#" + name
}
