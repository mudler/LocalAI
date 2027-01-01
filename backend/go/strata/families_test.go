package main

import (
	"os"
	"path/filepath"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The family table drives the load options, the launcher environment, the
// tokenizer helper's arguments and the end-of-turn tokens. These specs hold its
// shape, so a family added later cannot be half registered.
var _ = Describe("family table", func() {
	It("lists each family once, Qwen first", func() {
		seen := map[string]bool{}
		for _, f := range allFamilies() {
			Expect(f.name).ToNot(BeEmpty())
			Expect(seen).ToNot(HaveKey(f.name), "family %q is listed twice", f.name)
			seen[f.name] = true
		}
		Expect(allFamilies()[0].name).To(Equal(familyQwen))
	})

	It("gives every supported family but Qwen a parser, a launcher name and the helper argument", func() {
		for _, f := range allFamilies() {
			if f.name == familyQwen || f.refusal != "" {
				continue
			}
			Expect(f.parse).ToNot(BeNil(), f.name)
			Expect(f.engineEnv).To(Equal(f.name))
			Expect(f.helperArg).To(BeTrue(), f.name)
			Expect(f.eosTexts).ToNot(BeEmpty(), f.name)
			Expect(f.eosIDs).To(HaveLen(len(f.eosTexts)), f.name)
		}
	})

	It("keeps a refused family out of the supported names and without a parser", func() {
		f, ok := lookupFamily(familyDeepSeek41)
		Expect(ok).To(BeTrue())
		Expect(f.refusal).ToNot(BeEmpty())
		Expect(f.parse).To(BeNil())
		Expect(supportedFamilies()).To(Equal("qwen, hy4, inkling, glimmer or nemochonk"))
		Expect(unknownFamilyError("llama")).To(MatchError(`strata: family "llama" must be qwen, hy4, inkling, glimmer or nemochonk`))
	})

	It("does not know a family it was not given", func() {
		_, ok := lookupFamily("llama")
		Expect(ok).To(BeFalse())
		Expect(familyOrQwen("llama").name).To(BeEmpty())
	})

	It("adds the launcher variable unless the user set it", func() {
		c := loadConfig{}
		c.setEngineFamily(familyHy4)
		Expect(c.env).To(Equal([]string{"STRATA_ENGINE_FAMILY=hy4"}))

		c = loadConfig{env: []string{"STRATA_ENGINE_FAMILY=inkling"}}
		c.setEngineFamily(familyHy4)
		Expect(c.env).To(Equal([]string{"STRATA_ENGINE_FAMILY=inkling"}))

		c = loadConfig{}
		c.setEngineFamily(familyQwen)
		Expect(c.env).To(BeEmpty())
	})

	It("reads the family option through the table and refuses the refused one before anything else", func() {
		dir := GinkgoT().TempDir()
		exe := filepath.Join(dir, "engine")
		Expect(os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
		_, err := parseLoad(&pb.ModelOptions{ModelFile: dir, Options: []string{"family:deepseek41"}})
		Expect(err).To(MatchError(ContainSubstring("family:deepseek41 is not supported")))
		_, err = parseLoad(&pb.ModelOptions{ModelFile: dir, Options: []string{"family:llama", "engine_path:" + exe}})
		Expect(err).To(MatchError(ContainSubstring("must be qwen, hy4, inkling, glimmer or nemochonk")))
	})
})
