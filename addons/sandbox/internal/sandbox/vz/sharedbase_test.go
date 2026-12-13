package vz

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox/vz/vmm"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/sbtest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

var _ = Describe("sandboxes on clones of a shared base", func() {
	ctx := context.Background()
	var (
		fx       *fixture
		sharing  *sharedbase.Sharing
		cloneErr error
		clones   []string
	)
	// copyTree stands for the APFS clone, which only macOS has.
	copyTree := func(src, dst string) error {
		if cloneErr != nil {
			return cloneErr
		}
		clones = append(clones, src)
		return exec.Command("cp", "-a", src, dst).Run() // #nosec G204 -- test paths
	}
	put := func(p, body string) {
		GinkgoHelper()
		_, err := fx.store.Put(ctx, sbtest.Admin, p, strings.NewReader(body), workspace.PutOptions{Overwrite: true})
		Expect(err).ToNot(HaveOccurred())
	}
	lower := func(s *sbx, rel string) string {
		GinkgoHelper()
		b, err := os.ReadFile(filepath.Join(s.dir, "lower", "proj", rel))
		if errors.Is(err, os.ErrNotExist) {
			return ""
		}
		Expect(err).ToNot(HaveOccurred())
		return string(b)
	}

	BeforeEach(func() {
		cloneErr, clones = nil, nil
		dir := shortDir()
		sharing = &sharedbase.Sharing{Enabled: func() bool { return true }}
		b, err := newBackend(Options{StateDir: filepath.Join(dir, "state"), CacheDir: GinkgoT().TempDir(), ReadyTimeout: 2 * time.Second,
			BaseDir: filepath.Join(dir, "bases"), Sharing: sharing, BaseLimits: sharedbase.Options{Clone: copyTree}}, (&farm{}).make)
		Expect(err).ToNot(HaveOccurred())
		b.host = vmm.HostLimits{}
		b.loadImage = func(context.Context, string) (guestImage, error) { return fakeImage, nil }
		DeferCleanup(func() { _ = b.Close() })
		fx = newFixture(b, nil)
		put("/proj/a.txt", "one")
		put("/proj/b.txt", "two")
		fx.spec.Env.Store = sbtest.Keyed(fx.store)
	})

	It("starts from a clone of one base and brings it up to date", func() {
		one := fx.create()
		put("/proj/a.txt", "changed")
		Expect(fx.store.Delete(ctx, sbtest.Admin, "/proj/b.txt")).To(Succeed())
		two := fx.create()
		Expect(clones).To(HaveLen(2))
		Expect(clones[1]).To(Equal(clones[0]))
		Expect(lower(two, "a.txt")).To(Equal("changed"))
		Expect(lower(two, "b.txt")).To(BeEmpty())
		Expect(lower(one, "a.txt")).To(Equal("one"), "a sandbox's clone is its own")
		Expect(os.ReadFile(filepath.Join(clones[0], "proj", "a.txt"))).To(Equal([]byte("one")), "the base is never written")
		Expect(one.st.Cloned).To(BeTrue())
		Expect(sharing.Stats()).To(Equal(sharedbase.Stats{Shared: 2}))

		// A refresh writes into the clone and takes no new one.
		put("/proj/c.txt", "three")
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(clones).To(HaveLen(2))
		Expect(lower(one, "a.txt")).To(Equal("changed"))
		Expect(lower(one, "c.txt")).To(Equal("three"))
		Expect(one.st.Cloned).To(BeTrue())
	})

	It("finishes a refresh that can not read the changes in time", func() {
		s := fx.create()
		put("/proj/a.txt", "changed")
		Expect(s.Refresh(sandbox.WithSyncBudget(ctx, time.Nanosecond))).To(Succeed())
		Expect(lower(s, "a.txt")).To(Equal("changed"))
		Expect(s.st.Cloned).To(BeTrue())
	})

	It("takes a new base when the changes since the newest one are large", func() {
		fx.create()
		put("/proj/big.bin", strings.Repeat("x", 33<<20))
		two := fx.create()
		Expect(lower(two, "big.bin")).To(HaveLen(33 << 20))
		fx.create()
		Expect(clones).To(HaveLen(4)) // old, old then new, new
		Expect(clones[3]).To(Equal(clones[2]))
		Expect(clones[2]).ToNot(Equal(clones[1]))
	})

	It("copies all the files when the clone fails", func() {
		cloneErr = errors.New("not an APFS volume")
		s := fx.create()
		Expect(s.st.Cloned).To(BeFalse())
		Expect(lower(s, "a.txt")).To(Equal("one"))
		Expect(sharing.Stats().Copied).To(Equal(1))
		Expect(sharing.Stats().Fallback).To(ContainSubstring("not an APFS volume"))
		put("/proj/a.txt", "changed")
		Expect(s.Refresh(ctx)).To(Succeed())
		Expect(lower(s, "a.txt")).To(Equal("changed"))
	})

	It("copies the files through a store that names no view", func() {
		fx.spec.Env.Store = fx.store
		s := fx.create()
		Expect(s.st.Cloned).To(BeFalse())
		Expect(clones).To(BeEmpty())
	})
})
