package main

import (
	"fmt"
	"strings"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

// familySpec describes one model family the backend drives. A family is the
// part of the backend that differs from the others: its load options, its end
// of turn tokens, the engine program the launcher starts for it and whether
// the tokenizer helper needs to be told about it. The table below is the one
// place that lists them, so that adding a family means adding an entry and its
// own file, not editing a switch in every shared file.
type familySpec struct {
	name string

	// parse reads the family's load options. Nil for the Qwen family, which is
	// parsed inline by parseLoad.
	parse func(c loadConfig, kv map[string]string, opts *pb.ModelOptions) (loadConfig, error)

	// refusal, when set, makes the family known but not supported: load fails
	// with this text. Such an entry has no parse function.
	refusal string

	// engineEnv is the value of STRATA_ENGINE_FAMILY the launcher (strata-engine)
	// gets, which selects engines-<name>/ and the family's program. Empty for
	// Qwen, whose engine is the launcher's default.
	engineEnv string

	// helperArg makes the tokenizer helper get the family name as its third
	// argument; utf8 also makes it run with UTF-8 standard streams, because the
	// template and the model's output are not ASCII.
	helperArg bool
	utf8      bool

	// eosTexts are the tokens that end a reply, by name, and eosIDs their ids
	// for a tokenizer that cannot name them. Both empty: the Qwen defaults.
	eosTexts []string
	eosIDs   []int
}

// allFamilies lists every family in the order the error message names them. The
// Qwen family comes first and is the default when no family option is given.
// It is a function, not a variable: the parse functions reach back to the table
// (setEngineFamily), and a package-level variable would be an initialization cycle.
func allFamilies() []familySpec {
	return []familySpec{
		{name: familyQwen},
		{name: familyHy4, parse: parseHy4, engineEnv: familyHy4, helperArg: true, utf8: true, eosTexts: hy4EOSTexts, eosIDs: defaultHy4EOSIDs},
		{name: familyInkling, parse: parseInkling, engineEnv: familyInkling, helperArg: true, utf8: true, eosTexts: inklingEOSTexts, eosIDs: defaultInklingEOSIDs},
		{name: familyGlimmer, parse: parseGlimmer, engineEnv: familyGlimmer, helperArg: true, utf8: true, eosTexts: glimmerEOSTexts, eosIDs: defaultGlimmerEOSIDs},
		{name: familyNemochonk, parse: parseNemochonk, engineEnv: familyNemochonk, helperArg: true, utf8: true, eosTexts: nemochonkEOSTexts, eosIDs: defaultNemochonkEOSIDs},
		// DeepSeek V4.1: Strata ships an engine for it (strata-dsv41) since v0.2.39,
		// but this backend does not drive it. The helper still knows the name.
		{name: familyDeepSeek41, helperArg: true, refusal: "strata: family:deepseek41 is not supported: Strata v0.2.15 removed DeepSeek V4.1, and although it is back since v0.2.39 as the strata-dsv41 engine, this backend does not drive that engine"},
	}
}

// lookupFamily returns the family with that name.
func lookupFamily(name string) (familySpec, bool) {
	for _, f := range allFamilies() {
		if f.name == name {
			return f, true
		}
	}
	return familySpec{}, false
}

// familyOrQwen is lookupFamily for a name that parseLoad already checked.
func familyOrQwen(name string) familySpec {
	f, _ := lookupFamily(name)
	return f
}

// supportedFamilies are the names a model can select, for error messages:
// "qwen, hy4, inkling, glimmer or nemochonk".
func supportedFamilies() string {
	var names []string
	for _, f := range allFamilies() {
		if f.refusal == "" {
			names = append(names, f.name)
		}
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// unknownFamilyError is the load error for a family option that names no family.
func unknownFamilyError(name string) error {
	return fmt.Errorf("strata: family %q must be %s", name, supportedFamilies())
}

// setEngineFamily adds STRATA_ENGINE_FAMILY=<family> to the engine environment
// unless the user already set it. The launcher picks the engine package by this
// variable; a user who runs the family's program directly through engine_path
// is not affected by it.
func (c *loadConfig) setEngineFamily(family string) {
	f := familyOrQwen(family)
	if f.engineEnv == "" {
		return
	}
	for _, e := range c.env {
		if strings.HasPrefix(e, engineFamilyEnv+"=") {
			return
		}
	}
	c.env = append(c.env, engineFamilyEnv+"="+f.engineEnv)
}
