// SPDX-License-Identifier: MIT
package hostsettings

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/pkg/addons/contract"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The sandbox profile policy", func() {
	var dir, path string
	var s *Store
	ctx := context.Background()
	BeforeEach(func() {
		var err error
		dir, err = os.MkdirTemp("", "sbprofiles-")
		Expect(err).NotTo(HaveOccurred())
		path = filepath.Join(dir, "policy.json")
		s, err = Open(path, legacy())
		Expect(err).NotTo(HaveOccurred())
	})
	AfterEach(func() {
		if s != nil {
			Expect(s.Close()).To(Succeed())
		}
		Expect(os.RemoveAll(dir)).To(Succeed())
	})
	patch := func(body string) Patch {
		var p Patch
		ExpectWithOffset(1, json.Unmarshal([]byte(body), &p)).To(Succeed(), body)
		return p
	}

	It("is open until the owner restricts it, and the policy always carries the key", func() {
		snap, err := s.Snapshot(ctx)
		Expect(err).NotTo(HaveOccurred())
		p := snap.Policy.SandboxPolicy()
		Expect(p.Allows("heavy", "alice", "user")).To(BeTrue())
		Expect(p.DefaultProfile()).To(Equal("media"))
		raw, _ := json.Marshal(snap.Policy)
		Expect(string(raw)).To(ContainSubstring(`"sandbox_profiles":{"default":"","access":{},"memory_mib":0,"disk_mib":0,"pin_previous":[]}`))
	})

	It("is set as a whole, survives a reopen and is cleared by an empty object", func() {
		body := `{"sandbox_profiles":{"default":"media","access":{"heavy":{"roles":["admin"],"users":["carol"]}},"memory_mib":4096,"disk_mib":20480,"pin_previous":["media"]}}`
		snap, err := s.Update(ctx, patch(body), 1, "set-profiles")
		Expect(err).NotTo(HaveOccurred())
		p := snap.Policy.SandboxPolicy()
		Expect(p.DefaultProfile()).To(Equal("media"))
		Expect(p.Allows("heavy", "alice", "user")).To(BeFalse())
		Expect(p.Allows("heavy", "carol", "user")).To(BeTrue())
		Expect(p.Allows("heavy", "root", "admin")).To(BeTrue())
		Expect(p.MemoryMiB).To(Equal(4096))
		Expect(p.Pinned("media")).To(BeTrue())
		Expect(s.Close()).To(Succeed())
		s, err = Open(path, nil)
		Expect(err).NotTo(HaveOccurred())
		snap, err = s.Snapshot(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(snap.Policy.SandboxPolicy()).To(Equal(p))
		snap, err = s.Update(ctx, patch(`{"sandbox_profiles":{}}`), 2, "clear-profiles")
		Expect(err).NotTo(HaveOccurred())
		Expect(snap.Policy.SandboxPolicy().Allows("heavy", "alice", "user")).To(BeTrue())
	})

	It("derives startup preparation from the current owner snapshot without a chat identity", func() {
		raw, err := os.ReadFile("../../../../addons/sandbox/manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(raw)
		Expect(err).NotTo(HaveOccurred())
		d, ok := contract.PreparationFor(m.Capabilities.ToolDefinitions, "execution-image")
		Expect(ok).To(BeTrue())
		hint := s.PreparationHint(ctx, m, *d.Preparation)
		Expect(hint).NotTo(BeNil())
		Expect(hint.Default).To(Equal("media"))
		_, err = s.Update(ctx, patch(`{"sandbox_profiles":{"default":"office","pin_previous":["media"]}}`), 1, "choose-office")
		Expect(err).NotTo(HaveOccurred())
		hint = s.PreparationHint(ctx, m, *d.Preparation)
		Expect(hint.Default).To(Equal("office"))
		Expect(hint.Eligible).To(ConsistOf("base", "office"))
		_, err = s.Update(ctx, patch(`{"sandbox_profiles":{"default":"office","access":{"office":{"users":["alice"]}},"pin_previous":["base"]}}`), 2, "restrict-office")
		Expect(err).NotTo(HaveOccurred())
		hint = s.PreparationHint(ctx, m, *d.Preparation)
		Expect(hint.Default).To(BeEmpty())
		Expect(hint.Eligible).To(ConsistOf("media"))
		_, err = s.Update(ctx, patch(`{"chats_tool_providers":{"bash":"other-runner"}}`), 3, "pin-other")
		Expect(err).NotTo(HaveOccurred())
		Expect(s.PreparationHint(ctx, m, *d.Preparation)).To(BeNil())
		Expect(s.PreparationHint(ctx, contract.Manifest{}, *d.Preparation)).To(BeNil())
	})

	It("leaves the policy alone when a patch names other keys", func() {
		_, err := s.Update(ctx, patch(`{"sandbox_profiles":{"default":"media"}}`), 1, "a")
		Expect(err).NotTo(HaveOccurred())
		snap, err := s.Update(ctx, patch(`{"auto_upgrade_addons":true}`), 2, "b")
		Expect(err).NotTo(HaveOccurred())
		Expect(snap.Policy.SandboxPolicy().Default).To(Equal("media"))
	})

	It("refuses an invalid policy and keeps the revision", func() {
		for i, body := range []string{
			`{"sandbox_profiles":{"default":"Not A Profile"}}`,
			`{"sandbox_profiles":{"access":{"media":{"roles":["root"]}}}}`,
			`{"sandbox_profiles":{"memory_mib":3}}`,
			`{"sandbox_profiles":{"unknown":1}}`,
			`{"sandbox_profiles":{"pin_previous":["media","media"]}}`,
		} {
			_, err := s.Update(ctx, patch(body), 1, "bad-"+string(rune('a'+i)))
			Expect(err).To(MatchError(ErrInvalid), body)
		}
		snap, err := s.Snapshot(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(snap.Revision).To(Equal(uint64(1)))
	})

	It("refuses a patch whose key is null, a list or repeated", func() {
		for _, body := range []string{`{"sandbox_profiles":null}`, `{"sandbox_profiles":[]}`, `{"sandbox_profiles":{"default":"a","default":"b"}}`} {
			var p Patch
			if err := json.Unmarshal([]byte(body), &p); err == nil {
				_, err = s.Update(ctx, p, 1, "x-"+body[:10])
				Expect(err).To(HaveOccurred(), body)
			}
		}
	})

	It("opens a document written before the key existed", func() {
		_, err := s.Update(ctx, Patch{}, 1, "touch")
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Close()).To(Succeed())
		raw, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		var doc map[string]any
		Expect(json.Unmarshal(raw, &doc)).To(Succeed())
		var strip func(any)
		strip = func(v any) {
			switch m := v.(type) {
			case map[string]any:
				delete(m, "sandbox_profiles")
				for _, c := range m {
					strip(c)
				}
			}
		}
		strip(doc)
		old, _ := json.Marshal(doc)
		Expect(string(old)).NotTo(ContainSubstring("sandbox_profiles"))
		Expect(os.WriteFile(path, old, 0o600)).To(Succeed())
		s, err = Open(path, nil)
		Expect(err).NotTo(HaveOccurred())
		snap, err := s.Snapshot(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(snap.Policy.SandboxPolicy().Allows("media", "alice", "user")).To(BeTrue())
	})
})

var _ = Describe("The custom sandbox profiles", func() {
	var path string
	var s *Store
	ctx := context.Background()
	BeforeEach(func() {
		var err error
		path = filepath.Join(GinkgoT().TempDir(), "policy.json")
		s, err = Open(path, legacy())
		Expect(err).NotTo(HaveOccurred())
	})
	AfterEach(func() {
		Expect(s.Close()).To(Succeed())
	})
	patch := func(body string) Patch {
		var p Patch
		ExpectWithOffset(1, json.Unmarshal([]byte(body), &p)).To(Succeed(), body)
		return p
	}
	entry := func(id, tools string) string {
		return `{"id":"` + id + `","title":"Data","description":"Data work.","image":"registry.example/tools@sha256:` +
			strings.Repeat("a", 64) + `","cpus":0,"memory_mib":0,"disk_mib":0,"tools":` + tools + `}`
	}
	set := func(entries ...string) Patch {
		return patch(`{"sandbox_custom_profiles":[` + strings.Join(entries, ",") + `]}`)
	}
	policyJSON := func() string {
		snap, err := s.Snapshot(ctx)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		raw, err := json.Marshal(snap)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		return string(raw)
	}

	It("sets the list, keeps it over a reopen and drops the key when cleared", func() {
		Expect(policyJSON()).NotTo(ContainSubstring("sandbox_custom_profiles"))
		_, err := s.Update(ctx, set(entry("data", `["duckdb"]`), entry("plain", `[]`)), 1, "set")
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Close()).To(Succeed())
		s, err = Open(path, nil)
		Expect(err).NotTo(HaveOccurred())
		snap, err := s.Snapshot(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(snap.Policy.SandboxCustomProfiles).To(HaveLen(2))
		Expect(snap.Policy.SandboxCustomProfiles[0].Tools).To(Equal([]string{"duckdb"}))
		Expect(policyJSON()).To(ContainSubstring(`"tools":[]`))

		// A reader cannot change the stored list.
		snap.Policy.SandboxCustomProfiles[0].ID = "changed"
		snap.Policy.SandboxCustomProfiles[0].Tools[0] = "changed"
		Expect(policyJSON()).NotTo(ContainSubstring("changed"))

		_, err = s.Update(ctx, patch(`{"auto_upgrade_addons":true}`), 2, "other")
		Expect(err).NotTo(HaveOccurred())
		Expect(policyJSON()).To(ContainSubstring("sandbox_custom_profiles"))
		_, err = s.Update(ctx, set(), 3, "clear")
		Expect(err).NotTo(HaveOccurred())
		Expect(policyJSON()).NotTo(ContainSubstring("sandbox_custom_profiles"))
	})

	It("refuses an invalid list and leaves both sandbox settings alone", func() {
		for i, list := range []string{
			`[` + strings.Replace(entry("data", `[]`), `"cpus"`, `"extra":1,"cpus"`, 1) + `]`,
			`[` + strings.Replace(entry("data", `[]`), `"cpus":0,`, ``, 1) + `]`,
			`[` + strings.Replace(entry("data", `[]`), `"cpus":0`, `"cpus":0,"cpus":1`, 1) + `]`,
			`[` + entry("data", `null`) + `]`,
			`[` + entry("base", `[]`) + `]`,
			`{}`,
		} {
			var p Patch
			err := json.Unmarshal([]byte(`{"sandbox_profiles":{"default":"data"},"sandbox_custom_profiles":`+list+`}`), &p)
			if err == nil {
				_, err = s.Update(ctx, p, 1, fmt.Sprintf("bad-%d", i))
			}
			Expect(err).To(MatchError(ErrInvalid), list)
		}
		snap, err := s.Snapshot(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(snap.Revision).To(Equal(uint64(1)))
		Expect(snap.Policy.SandboxPolicy().Default).To(BeEmpty())
		Expect(snap.Policy.SandboxCustomProfiles).To(BeEmpty())
	})

	It("saves the definition and its access as one revision, with CAS and replay", func() {
		body := patch(`{"sandbox_custom_profiles":[` + entry("data", `[]`) + `],"sandbox_profiles":{"access":{"data":{"roles":["admin"]}}}}`)
		snap, err := s.Update(ctx, body, 1, "both")
		Expect(err).NotTo(HaveOccurred())
		Expect(snap.Revision).To(Equal(uint64(2)))
		Expect(snap.Policy.SandboxCustomProfiles).To(HaveLen(1))
		Expect(snap.Policy.SandboxPolicy().Allows("data", "alice", "user")).To(BeFalse())
		_, err = s.Update(ctx, set(), 1, "stale")
		Expect(err).To(MatchError(ErrConflict))
		replay, err := s.Update(ctx, body, 1, "both")
		Expect(err).NotTo(HaveOccurred())
		Expect(replay).To(Equal(snap))
		_, err = s.Update(ctx, set(), 1, "both")
		Expect(err).To(MatchError(ErrOperationMismatch))
	})
})
