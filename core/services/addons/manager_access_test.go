// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/setupstate"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("per-user add-on access in the manager", func() {
	var (
		m      *Manager
		digest = strings.Repeat("a", 64)
		outage = errors.New("the account store is down")
	)

	// Add-ons "a" and "b" are the same but for their identifier.
	BeforeEach(func() {
		cfg, c, i := fixture()
		m = open(cfg, c, i)
		v := contract.VersionRange{Min: 1, Max: 1}
		for _, id := range []string{"a", "b"} {
			ui := &contract.UI{Entry: "ui.js", SDK: v, Pages: []string{"home"}, MainPage: "home", Icon: "icon.png", Glyph: "glyph.png"}
			image := func(path string) *packages.PackageIcon {
				return &packages.PackageIcon{Path: path, Digest: "sha256:00", Size: 1, MediaType: "image/png"}
			}
			r := packages.PackageReceipt{Directory: GinkgoT().TempDir(), Digest: "sha256:" + digest, Icon: image("icon.png"), Glyph: image("glyph.png"),
				Manifest: contract.Manifest{SchemaVersion: 1, ID: id, Version: "1.0.0", Executable: "bin/x", OS: "linux", Arch: "amd64", Host: v, API: contract.VersionRange{Min: 2, Max: 2}, Protocol: v, DataFormat: v, FeatureLevel: 14, Capabilities: contract.Capabilities{Service: true, UI: ui}}}
			m.journal.Addons[id] = Status{AddonID: id, Installed: true, DesiredEnabled: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: r}}}
		}
	})

	// calls are the reads that name one add-on.
	calls := map[string]func(who contract.Actor, id string) error{
		"AppAsset": func(who contract.Actor, id string) error { _, _, e := m.AppAsset(ctx, who, id, digest); return e },
		"AppIcon":  func(who contract.Actor, id string) error { _, e := m.AppIcon(ctx, who, id, 1); return e },
		"AppGlyph": func(who contract.Actor, id string) error { _, e := m.AppGlyph(ctx, who, id, 1); return e },
		"UpdateStatus": func(who contract.Actor, id string) error {
			_, e := m.UpdateStatus(ctx, who, id)
			return e
		},
	}

	listed := func(who contract.Actor) []string {
		GinkgoHelper()
		list, e := m.Apps(ctx, who)
		Expect(e).NotTo(HaveOccurred())
		out := []string{}
		for _, a := range list {
			out = append(out, a.ID)
		}
		return out
	}

	// onlyA refuses "b" to the reader. It also proves that no lock of the
	// manager is held: the real check reads a database.
	onlyA := func(_ context.Context, who contract.Actor, id string) error {
		defer GinkgoRecover()
		Expect(m.mu.TryLock()).To(BeTrue(), "the check ran under the manager lock")
		m.mu.Unlock()
		if who == user && id != "a" {
			return ErrForbidden
		}
		return nil
	}

	It("names every enabled add-on for the host, whoever may use it, and no disabled one", func() {
		m.SetAccess(onlyA)
		st := m.journal.Addons["a"]
		st.DesiredEnabled = false
		m.journal.Addons["a"] = st
		list, e := m.EnabledApps(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].ID).To(Equal("b"))
	})

	It("keeps every add-on when no check is set", func() {
		Expect(listed(user)).To(Equal([]string{"a", "b"}))
		for name, call := range calls {
			if name != "UpdateStatus" {
				Expect(call(user, "b")).To(Succeed(), name)
			}
		}
	})

	It("hides a refused add-on and answers for it as for an unknown one", func() {
		m.SetAccess(onlyA)
		Expect(listed(user)).To(Equal([]string{"a"}))
		for name, call := range calls {
			unknown := call(user, "missing")
			Expect(unknown).To(Equal(ErrForbidden), name)
			Expect(call(user, "b")).To(Equal(unknown), name)
			if name != "UpdateStatus" {
				Expect(call(user, "a")).To(Succeed(), name)
				Expect(call(actor, "b")).To(Succeed(), name+" for another actor")
			}
		}
		Expect(listed(actor)).To(Equal([]string{"a", "b"}))
	})

	It("gives a refused add-on the answer of an unknown one while recovery is required", func() {
		m.SetAccess(onlyA)
		m.uncertain = true
		for name, call := range calls {
			Expect(call(user, "b")).To(MatchError(ErrRecoveryRequired), name)
			Expect(call(user, "missing")).To(MatchError(ErrRecoveryRequired), name)
		}
	})

	It("asks the check on every call", func() {
		refused := false
		m.SetAccess(func(context.Context, contract.Actor, string) error {
			if refused {
				return ErrForbidden
			}
			return nil
		})
		Expect(calls["AppIcon"](user, "b")).To(Succeed())
		refused = true
		Expect(calls["AppIcon"](user, "b")).To(Equal(ErrForbidden))
		Expect(listed(user)).To(BeEmpty())
	})

	// The deployment requires an add-on; the allowlist decides who uses it. A
	// requirement keeps it installed and on, it lets nobody in.
	It("hides a required add-on from a user it refuses, and tells only an administrator that it is required", func() {
		st := m.journal.Addons["b"]
		r := &st.Generations[0].Receipt
		r.Verification, r.SourceID, r.SourceURL, r.Signer = "sha256+sigstore", "distro", "oci://example.com/distro", "signer"
		m.journal.Addons["b"] = st
		m.SetRequired([]RequiredAddon{{ID: "b", SourceID: "distro", SourceURL: "oci://example.com/distro", Signer: "signer"}})
		m.SetAccess(onlyA)
		Expect(listed(user)).To(Equal([]string{"a"}))
		Expect(calls["AppIcon"](user, "b")).To(Equal(ErrForbidden))
		list, e := m.Apps(ctx, actor)
		Expect(e).NotTo(HaveOccurred())
		required := map[string]bool{}
		for _, a := range list {
			Expect(a.Admin).NotTo(BeNil(), a.ID)
			required[a.ID] = a.Admin.Required
		}
		Expect(required).To(Equal(map[string]bool{"a": false, "b": true}))
	})

	It("gives a user no setup page, also of an add-on the user may not use", func() {
		m.SetSetupState(func() (setupstate.Status, bool) {
			return setupstate.Status{AddonID: "b", Page: "home", Pending: true}, true
		})
		m.SetAccess(onlyA)
		list, e := m.Apps(ctx, user)
		Expect(e).NotTo(HaveOccurred())
		Expect(m.AppSetup(ctx, user, list)).To(BeNil())
		list, e = m.Apps(ctx, actor)
		Expect(e).NotTo(HaveOccurred())
		Expect(m.AppSetup(ctx, actor, list)).To(Equal(&apps.Setup{AddonID: "b", Path: "/app/addons/b/home", Pending: true}))
	})

	It("is unavailable, never allowed, when the check cannot answer for one add-on", func() {
		m.SetAccess(func(_ context.Context, _ contract.Actor, id string) error {
			if id == "b" {
				return outage
			}
			return nil
		})
		list, e := m.Apps(ctx, user)
		Expect(e).To(MatchError(outage))
		Expect(list).To(BeNil(), "no part of the list is served")
		for name, call := range calls {
			Expect(call(user, "b")).To(MatchError(outage), name)
		}
	})

	It("reads the access of the reader once for the whole list, and again on the next call", func() {
		reads := 0
		m.SetAccessOf(func(_ context.Context, who contract.Actor) (func(string) error, error) {
			defer GinkgoRecover()
			Expect(m.mu.TryLock()).To(BeTrue(), "the check ran under the manager lock")
			m.mu.Unlock()
			reads++
			return func(id string) error {
				if who == user && id != "a" {
					return ErrForbidden
				}
				return nil
			}, nil
		})
		Expect(listed(user)).To(Equal([]string{"a"}))
		Expect(reads).To(Equal(1), "one read for two add-ons")
		Expect(listed(user)).To(Equal([]string{"a"}))
		Expect(reads).To(Equal(2), "no answer is kept across calls")
		Expect(calls["AppIcon"](user, "b")).To(Equal(ErrForbidden))
	})

	It("fails the whole list when the access of the reader cannot be read, and hides all when it is refused", func() {
		var answer error
		m.SetAccessOf(func(context.Context, contract.Actor) (func(string) error, error) {
			return nil, answer
		})
		answer = outage
		list, e := m.Apps(ctx, user)
		Expect(e).To(MatchError(outage))
		Expect(list).To(BeNil())
		Expect(calls["AppIcon"](user, "a")).To(MatchError(outage))
		answer = fmt.Errorf("account refused: %w", ErrForbidden)
		Expect(listed(user)).To(BeEmpty())
		Expect(calls["AppIcon"](user, "a")).To(Equal(ErrForbidden))
	})
})
