package workspace

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
)

// ViewKey names the content that Materialize builds for v. Two views with the
// same key hold the same files at the same paths, so a holder of a
// materialized tree may give a copy of it to a second holder whose view has
// the same key.
//
// The first historyKeyLen characters name the history of the store alone
// (View.History): when they change, no tree that was built before has a key
// that can still be asked for, and its holder may remove it.
//
// It covers who reads (the principal, its groups and its fence) and what is
// read (each readable folder, where it appears, its mode and the Shown mark of
// a gated folder). The chat is left out on purpose: two chats that reach the
// same folders share one key.
//
// Only the holder of the store can compute it, from a view the store made: a
// key from anywhere else could give one user the files of another.
func ViewKey(v View) string {
	type mount struct {
		At    string
		Path  string
		Node  int64
		Mode  Mode
		Shown string
	}
	k := struct {
		Version   int
		Principal string
		Groups    []string
		Fence     [][]FenceRoot
		Mounts    []mount
		History   string
	}{Version: 2, History: v.History, Principal: v.Actor.Principal, Groups: slices.Clone(v.Actor.Groups), Fence: v.Actor.fence}
	slices.Sort(k.Groups)
	for _, m := range v.Mounts {
		if m.Mode < ModeRead {
			continue // Materialize leaves it out
		}
		k.Mounts = append(k.Mounts, mount{At: m.At, Path: m.Path, Node: m.NodeID, Mode: m.Mode, Shown: m.Shown})
	}
	slices.SortFunc(k.Mounts, func(a, b mount) int { return cmp.Compare(a.At, b.At) })
	b, err := json.Marshal(k)
	if err != nil {
		panic(err) // strings and integers only
	}
	history, sum := sha256.Sum256([]byte(v.History)), sha256.Sum256(b)
	return hex.EncodeToString(history[:])[:historyKeyLen] + hex.EncodeToString(sum[:])[:sha256.Size*2-historyKeyLen]
}

// historyKeyLen is how much of a ViewKey names the history alone.
const historyKeyLen = 16

// HistoryOfKey is the part of a ViewKey that names the history of the store.
func HistoryOfKey(key string) string { return key[:min(len(key), historyKeyLen)] }
