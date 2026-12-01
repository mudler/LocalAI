package llamacpp_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	es "github.com/mudler/LocalAI/pkg/enginesettings"
	lc "github.com/mudler/LocalAI/pkg/enginesettings/llamacpp"
)

const llamaBackendDir = "../../../backend/cpp/llama-cpp"

func readBackendFile(name string) string {
	b, err := os.ReadFile(filepath.Join(llamaBackendDir, name))
	Expect(err).ToNot(HaveOccurred())
	return string(b)
}

var _ = Describe("the switches of the LocalAI llama.cpp patches", func() {
	It("lists the Metal switches of patches 0070 and 0071", func() {
		got := map[string]string{}
		for _, s := range lc.PatchSwitches {
			got[s.Option] = s.Env
		}
		Expect(got).To(HaveKeyWithValue("localai_metal_moe_fewrow", "LLAMA_LOCALAI_METAL_MOE_FEWROW"))
		Expect(got).To(HaveKeyWithValue("localai_metal_fa_gqa", "LLAMA_LOCALAI_METAL_FA_GQA"))
	})

	It("has one LocalAI-only bool setting per switch, in the patches group, with its variable and hardware", func() {
		byKey := map[string]es.Flag{}
		for _, f := range engine.Schema().Flags {
			byKey[f.Key] = f
		}
		for _, s := range lc.PatchSwitches {
			f, ok := byKey[s.Option]
			Expect(ok).To(BeTrue(), s.Option)
			Expect(f.Option).To(Equal(s.Option))
			Expect(f.Type).To(Equal(es.TypeBool))
			Expect(f.Group).To(Equal(lc.GroupPatches))
			Expect(f.LocalAIOnly).To(BeTrue())
			Expect(f.Env).To(Equal(s.Env))
			Expect(f.Hardware).ToNot(BeEmpty())
			Expect(f.Doc).ToNot(BeEmpty())
			if s.On {
				Expect(f.Default).To(Equal("on"))
			} else {
				Expect(f.Default).To(Equal("off"))
			}
		}
		Expect(engine.Schema().Groups).To(ContainElement(lc.GroupPatches))
	})

	It("names variables the patches read, with the defaults PATCHES.md states", func() {
		doc := readBackendFile("PATCHES.md")
		for _, s := range lc.PatchSwitches {
			src := readBackendFile(filepath.Join("patches", s.Patch))
			Expect(src).To(ContainSubstring(fmt.Sprintf(`getenv("%s")`, s.Env)), s.Patch)
			// A patch that is on by default runs unless the variable is "0";
			// PATCHES.md says how to turn it off (or on).
			flip, option := "0", "false"
			if !s.On {
				flip, option = "1", "true"
			}
			for _, want := range []string{fmt.Sprintf("`%s=%s`", s.Env, flip), "`" + s.Patch + "`", fmt.Sprintf("`%s:%s`", s.Option, option)} {
				Expect(strings.Contains(doc, want)).To(BeTrue(), "PATCHES.md does not say %s", want)
			}
		}
	})

	It("matches the table of the backend that sets the variables", func() {
		src := readBackendFile("patch_switches.h")
		re := regexp.MustCompile(`\{\s*"([a-z0-9_]+)",\s*"([A-Z0-9_]+)"\s*\}`)
		cpp := map[string]string{}
		for _, m := range re.FindAllStringSubmatch(src, -1) {
			cpp[m[1]] = m[2]
		}
		goTable := map[string]string{}
		for _, s := range lc.PatchSwitches {
			goTable[s.Option] = s.Env
		}
		Expect(cpp).To(Equal(goTable))
	})

	It("has an Upstream llama.cpp preset that turns every switch off", func() {
		var up es.Preset
		for _, p := range engine.Schema().Presets {
			if p.ID == "upstream" {
				up = p
			}
		}
		Expect(up.Profile).To(BeFalse())
		Expect(up.Settings).To(HaveLen(len(lc.PatchSwitches)))
		for _, s := range lc.PatchSwitches {
			Expect(up.Settings).To(HaveKeyWithValue(s.Option, false))
		}
	})

	It("keeps the switches out of a built llama-server command", func() {
		res, err := engine.BuildCommand(es.Config{"options": []any{"localai_metal_fa_gqa:false"}})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Command).To(Equal("llama-server"))
	})

	It("refuses a variable on a setting llama-server also has", func() {
		e := lc.Engine()
		for i := range e.Flags {
			if e.Flags[i].Key == "ubatch" {
				e.Flags[i].Env = "LLAMA_LOCALAI_X"
			}
		}
		Expect(e.Validate()).To(MatchError(ContainSubstring("must be LocalAI only")))
	})
})
