package addons

import (
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
)

// The tools a person switched off are stored by who serves them and shown to
// the page by the names the agent has for them now.

func optionRef(o DelegationToolOption) delegations.ToolRef {
	return delegations.ToolRef{Name: o.Name, ID: o.ID, Aliases: o.Aliases}
}

// listedRefs are the tools that the agent has now, and their IDs.
func listedRefs(tools []DelegationToolOption) ([]delegations.ToolRef, map[string]bool) {
	var refs []delegations.ToolRef
	present := map[string]bool{}
	for _, o := range tools {
		if o.StandIn || o.Unavailable {
			continue
		}
		refs = append(refs, optionRef(o))
		present[o.ID] = true
	}
	return refs, present
}

// storedRef is a tool of the stored list that the agent does not have now.
func storedRef(t delegations.AgentTool) delegations.ToolRef {
	ref := delegations.ToolRef{Name: t.Name}
	switch {
	case strings.HasPrefix(t.Source, "connector:"):
		ref.ID = t.Source
	case strings.HasPrefix(t.Name, "addon__"):
		ref.ID = "addon:" + t.Name
	}
	return ref
}

// excludedNames are the names that are switched off: those of the listed tools
// that an entry matches, and of the entries that match none.
func excludedNames(list []delegations.ExcludedTool, tools []DelegationToolOption) []string {
	refs, present := listedRefs(tools)
	var out []string
	listed := map[string]bool{}
	for _, r := range refs {
		listed[r.Name] = true
		if delegations.Excludes(list, r, present) {
			out = append(out, r.Name)
		}
	}
	for _, e := range list {
		if e.Name != "" && !listed[e.Name] && !slices.ContainsFunc(refs, func(r delegations.ToolRef) bool { return e.Matches(r, present) }) {
			out = append(out, e.Name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// switchedOff is what a save that names every switched-off tool (off) stores,
// from what was stored. An entry that the person could not see stays.
func switchedOff(was []delegations.ExcludedTool, off []string, tools []DelegationToolOption) []delegations.ExcludedTool {
	refs, present := listedRefs(tools)
	var out []delegations.ExcludedTool
	known, listed := map[string]bool{}, map[string]bool{}
	for _, r := range refs {
		listed[r.Name] = true
		if slices.Contains(off, r.Name) {
			out, known[r.Name] = append(out, delegations.ExcludedTool{Name: r.Name, ID: r.ID}), true
		}
	}
	for _, e := range was {
		known[e.Name] = true
		if e.ID != "" && present[e.ID] {
			continue // named above when it stays off
		}
		matched, allowed := false, false
		for _, r := range refs {
			if e.Matches(r, present) {
				matched = true
				allowed = allowed || !slices.Contains(off, r.Name)
			}
		}
		switch {
		case matched && !allowed:
			out = append(out, e)
		case matched:
			// The person allowed a tool that has the name. That says nothing
			// about the tool they switched off.
			if e.ID != "" {
				out = append(out, delegations.ExcludedTool{ID: e.ID})
			}
		case e.Name == "" || listed[e.Name] || slices.Contains(off, e.Name):
			out = append(out, e)
		}
	}
	for _, n := range off {
		if !known[n] {
			out = append(out, delegations.ExcludedTool{Name: n})
		}
	}
	return out
}

// allowNames takes back the entries that switch off a tool of one of names,
// as a save that ticks it does.
func allowNames(list []delegations.ExcludedTool, names []string, tools []DelegationToolOption) []delegations.ExcludedTool {
	refs, present := listedRefs(tools)
	var out []delegations.ExcludedTool
	for _, e := range list {
		keep := true
		for _, n := range names {
			i := slices.IndexFunc(refs, func(r delegations.ToolRef) bool { return r.Name == n })
			switch {
			case i < 0:
				keep = keep && !(e.ID == "" && e.Name == n)
			case !e.Matches(refs[i], present):
			case e.ID == "" || e.ID == refs[i].ID:
				keep = false
			default:
				e.Name = ""
			}
		}
		if keep {
			out = append(out, e)
		}
	}
	return out
}
