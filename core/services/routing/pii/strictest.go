package pii

import (
	"slices"
	"strings"
)

func stricter(a, b Action) Action {
	if actionRank(b) > actionRank(a) {
		return b
	}
	return a
}

// RestrictionFromRaw is a policy that only adds to others in Strictest: unlike
// NERConfigFromRaw it leaves an unset default action unset.
func RestrictionFromRaw(minScore float32, defaultAction string, entityActions map[string]string) NERConfig {
	return NERConfig{
		MinScore:      minScore,
		DefaultAction: validAction(defaultAction),
		EntityActions: validActions(entityActions),
	}
}

// Strictest combines the policies of detectors that stand in for each other,
// so that no scan is weaker than under any of them. restriction can only
// tighten the result. policies must not be empty; detector and Source of the
// result are those of the first.
func Strictest(restriction NERConfig, policies ...NERConfig) NERConfig {
	out := policies[0]
	out.EntityActions = map[string]Action{}
	out.ExtendToNextWord, out.ExtendToPreviousWord = nil, nil
	all := append(slices.Clone(policies), restriction)
	for _, p := range all {
		out.DefaultAction = stricter(out.DefaultAction, p.DefaultAction)
		out.ExtendToNextWord = union(out.ExtendToNextWord, p.ExtendToNextWord)
		out.ExtendToPreviousWord = union(out.ExtendToPreviousWord, p.ExtendToPreviousWord)
		for group := range p.EntityActions {
			for _, q := range all {
				if a, ok := q.ResolveAction(group); ok {
					out.EntityActions[group] = stricter(out.EntityActions[group], a)
				}
			}
		}
	}
	for _, p := range policies[1:] {
		out.MinScore = min(out.MinScore, p.MinScore)
		// A protected term is an exemption: every detector must grant it.
		out.ProtectedTerms = slices.DeleteFunc(slices.Clone(out.ProtectedTerms), func(term string) bool {
			return !slices.ContainsFunc(p.ProtectedTerms, func(t string) bool { return strings.EqualFold(t, term) })
		})
	}
	// Zero means unset here, not "keep everything".
	if restriction.MinScore > 0 {
		out.MinScore = min(out.MinScore, restriction.MinScore)
	}
	return out
}

func union(a, b []string) []string {
	for _, s := range b {
		if !slices.Contains(a, s) {
			a = append(a, s)
		}
	}
	return a
}
