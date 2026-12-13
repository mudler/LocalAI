// SPDX-License-Identifier: MIT
package backends_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/addons/sandbox/internal/backends"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the choice to share files between sandboxes", func() {
	var dir string
	BeforeEach(func() { dir = GinkgoT().TempDir() })

	// open is a selector under a release with the given defaults.
	openWith := func(p sharedbase.Policy) *backends.Selector {
		no := func() (sandbox.Backend, error) { return nil, errors.New("not used") }
		s, err := backends.Open(backends.Options{DataDir: dir, KVM: no, GVisor: no, VZ: no, Host: no, Sharing: p})
		Expect(err).ToNot(HaveOccurred())
		return s
	}
	saved := func() map[string]any {
		raw, err := os.ReadFile(filepath.Join(dir, "settings.json"))
		Expect(err).ToNot(HaveOccurred())
		var m map[string]any
		Expect(json.Unmarshal(raw, &m)).To(Succeed())
		return m
	}
	// later is a release that shares by default on gVisor.
	later := sharedbase.Policy{"gvisor": {Able: true, ByDefault: true}, "vz": {Able: true}}

	It("is off on every backend of this release while nobody chose", func() {
		s := openWith(nil)
		for _, b := range []backends.Setting{backends.GVisor, backends.VZ, backends.KVM, backends.Host} {
			Expect(s.Sharing(b).On()).To(BeFalse(), string(b))
		}
	})

	It("saves no choice until the administrator makes one, so a later default applies", func() {
		s := openWith(nil)
		Expect(s.Set(backends.GVisor)).To(Succeed())
		Expect(s.SetStartLimit(backends.MinStartLimit)).To(Succeed())
		Expect(saved()).ToNot(HaveKey("sharedBase"))
		s = openWith(later)
		Expect(s.Sharing(backends.GVisor).On()).To(BeTrue())
		Expect(s.Sharing(backends.VZ).On()).To(BeFalse(), "the default is per backend")
	})

	It("keeps an explicit off when a later release shares by default", func() {
		s := openWith(nil)
		Expect(s.SetSharedBase(false)).To(Succeed())
		Expect(saved()).To(HaveKeyWithValue("sharedBase", false))
		// Another setting does not drop it.
		Expect(s.Set(backends.GVisor)).To(Succeed())
		Expect(s.SetStartLimit(backends.MinStartLimit)).To(Succeed())
		Expect(openWith(later).Sharing(backends.GVisor).On()).To(BeFalse())
	})

	It("keeps an explicit on, for the backends that can share", func() {
		Expect(openWith(nil).SetSharedBase(true)).To(Succeed())
		s := openWith(nil)
		Expect(s.Sharing(backends.GVisor).On()).To(BeTrue())
		Expect(s.Sharing(backends.VZ).On()).To(BeTrue())
		Expect(s.Sharing(backends.KVM).On()).To(BeTrue())
		Expect(s.Sharing(backends.Host).On()).To(BeFalse(), "the host backend never shares")
	})

	It("does not turn on KVM with an on that was saved before KVM could share", func() {
		Expect(os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"backend":"auto","sharedBase":true}`), 0o600)).To(Succeed())
		s := openWith(nil)
		// Another setting does not make it a newer choice.
		Expect(s.SetStartLimit(backends.MinStartLimit)).To(Succeed())
		Expect(s.Set(backends.Auto)).To(Succeed())
		s = openWith(nil)
		Expect(s.Sharing(backends.GVisor).On()).To(BeTrue())
		Expect(s.Sharing(backends.VZ).On()).To(BeTrue())
		Expect(s.Sharing(backends.KVM).On()).To(BeFalse())
		// Choosing again, now that KVM can share, includes it.
		Expect(s.SetSharedBase(true)).To(Succeed())
		Expect(openWith(nil).Sharing(backends.KVM).On()).To(BeTrue())
		Expect(s.Set(backends.KVM)).To(Succeed())
		Expect(openWith(nil).Sharing(backends.KVM).On()).To(BeTrue())
	})

	It("shows KVM as not chosen while only an earlier on is saved", func() {
		Expect(os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"backend":"kvm","sharedBase":true}`), 0o600)).To(Succeed())
		ok := func() (sandbox.Backend, error) { return &stub{name: "kvm"}, nil }
		no := func() (sandbox.Backend, error) { return nil, sandbox.ErrUnsupported }
		s, err := backends.Open(backends.Options{DataDir: dir, KVM: ok, GVisor: no, VZ: no, Host: no})
		Expect(err).ToNot(HaveOccurred())
		Expect(s.Status().SharedBase).To(Equal(backends.SharedBaseStatus{Supported: true}))
	})

	It("applies to the next sandbox without a new backend", func() {
		s := openWith(nil)
		sharing := s.Sharing(backends.GVisor)
		Expect(s.SetSharedBase(true)).To(Succeed())
		Expect(sharing.On()).To(BeTrue())
	})

	It("keeps the choice when the backend choice in the file cannot be used", func() {
		Expect(os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"backend":"nope","sharedBase":false}`), 0o600)).To(Succeed())
		Expect(openWith(later).Sharing(backends.GVisor).On()).To(BeFalse())
	})

	It("shows what holds, whether it was chosen and why a sandbox copied", func() {
		ok := func() (sandbox.Backend, error) { return &stub{name: "gvisor"}, nil }
		no := func() (sandbox.Backend, error) { return nil, sandbox.ErrUnsupported }
		s, err := backends.Open(backends.Options{DataDir: dir, KVM: no, GVisor: ok, VZ: no, Host: no})
		Expect(err).ToNot(HaveOccurred())
		Expect(s.Status().SharedBase).To(Equal(backends.SharedBaseStatus{Supported: true}))
		Expect(s.SetSharedBase(true)).To(Succeed())
		s.Sharing(backends.GVisor).Made(sharedbase.ModeShared, nil)
		s.Sharing(backends.GVisor).Made(sharedbase.ModeCopy, errors.New("no room"))
		Expect(s.Status().SharedBase).To(Equal(backends.SharedBaseStatus{Supported: true, Enabled: true, Chosen: true,
			Stats: sharedbase.Stats{Shared: 1, Copied: 1, Fallback: "no room"}}))
	})

	// The add-on's constructors ask for their Sharing while the selector
	// starts them, so the first call must not wait on itself.
	It("starts a backend whose constructor asks for its sharing", func() {
		var s *backends.Selector
		asks := func(kind backends.Setting) func() (sandbox.Backend, error) {
			return func() (sandbox.Backend, error) {
				Expect(s.Sharing(kind)).ToNot(BeNil())
				return &stub{name: string(kind)}, nil
			}
		}
		no := func() (sandbox.Backend, error) { return nil, sandbox.ErrUnsupported }
		s, err := backends.Open(backends.Options{DataDir: dir, KVM: no, GVisor: asks(backends.GVisor), VZ: asks(backends.VZ), Host: no})
		Expect(err).ToNot(HaveOccurred())
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			_, err := s.Backend()
			Expect(err).ToNot(HaveOccurred())
			Expect(s.Status().Active).To(Equal("gvisor"))
		}()
		Eventually(done, "5s").Should(BeClosed())
	})
})
