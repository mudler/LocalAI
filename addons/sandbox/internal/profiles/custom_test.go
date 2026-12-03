package profiles_test

import (
	"context"
	"errors"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/profiles"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox/ociimage"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func custom(id, image string) contract.ImageProfile {
	return contract.ImageProfile{ID: id, Title: "Title " + id, Image: ref(image),
		CPUs: 4, MemoryMiB: 8192, DiskMiB: 30720, Tools: []string{"python3", "terraform"}}
}

// selected is what the host sends with a call for p, when live exist.
func selected(p contract.ImageProfile, live ...string) *contract.CustomProfiles {
	return &contract.CustomProfiles{Selected: &p, Live: append(live, p.ID)}
}

func overlay(base, image string) string { return ociimage.OverlayRef(ref(base), ref(image)) }

type customHost struct {
	c     *fakeCache
	dir   string
	inUse map[string]bool
}

func newHost() *customHost {
	return &customHost{c: newCache(), inUse: map[string]bool{}}
}

// release is a Delivery of the release with the given base image, on the data
// folder of the host.
func (h *customHost) release(t *testing.T, base string) *profiles.Delivery {
	t.Helper()
	if h.dir == "" {
		h.dir = t.TempDir()
	}
	images := profiles.Images{}
	if base != "" {
		images["base"] = ref(base)
	}
	return newDelivery(t, h.c, images, func(o *profiles.Options) {
		o.DataDir = h.dir
		o.InUse = func() map[string]bool { return h.inUse }
	})
}

func stateOf(d *profiles.Delivery, id string) profiles.State {
	for _, s := range d.Status(context.Background()) {
		if s.ID == id {
			return s
		}
	}
	return profiles.State{}
}

func TestCustomProfileRunsTheOverlayOfBaseAndImage(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	d := h.release(t, "base1")
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	// A declared ID is not replaced by what the host sends.
	d.Sync(context.Background(), selected(custom("media", "custom2"), "tools"))

	got, err := d.Resolve(context.Background(), "tools", false, profiles.Caps{MemoryMiB: 1024, DiskMiB: 999999})
	g.Expect(err).ToNot(HaveOccurred())
	g.Expect(got).To(Equal(profiles.Choice{ID: "tools", Image: overlay("base1", "custom1"), CPUs: 4, Memory: 1024 << 20, Disk: 30720 << 20}))
	g.Expect(d.Current("tools")).To(Equal(overlay("base1", "custom1")))
	g.Expect(d.Current("media")).To(BeEmpty())

	known := d.Known()
	g.Expect(known).To(HaveLen(len(profiles.Declared()) + 1))
	last := known[len(known)-1]
	g.Expect(last.ID).To(Equal("tools"))
	g.Expect(last.ToolList()).To(Equal("python3, terraform"))

	st := stateOf(d, "tools")
	g.Expect(st.Phase).To(Equal(profiles.PhaseReady))
	g.Expect(st.Rev).To(Equal(contract.ImageRev(ref("custom1"))))
	g.Expect(stateOf(d, "base").Rev).To(BeEmpty())

	// The definition is remembered across a restart, and Known sorts by ID.
	d = h.release(t, "base1")
	d.Sync(context.Background(), selected(custom("alpha", "custom2"), "tools"))
	ids := []string{}
	for _, p := range d.Known() {
		ids = append(ids, p.ID)
	}
	g.Expect(ids).To(Equal([]string{"base", "media", "office", "alpha", "tools"}))
	g.Expect(stateOf(d, "alpha").Phase).To(Equal(profiles.PhaseIdle))
}

func TestAnUpgradePreparesTheCustomImageAgain(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	set := selected(custom("tools", "custom1"))
	d := h.release(t, "base1")
	d.Sync(context.Background(), set)
	mustResolve(t, d, "tools")

	d = h.release(t, "base2")
	d.Sync(context.Background(), set)
	g.Expect(mustResolve(t, d, "tools").Image).To(Equal(overlay("base2", "custom1")))
	g.Expect(h.c.pulls[overlay("base2", "custom1")]).To(Equal(1))
	g.Expect(h.c.forgot).To(ContainElement(overlay("base1", "custom1")))

	h.c.cached[ref("base3")] = true
	h.c.failing[overlay("base3", "custom1")] = errors.New("registry unreachable")
	// Without a Sync the old composite is still cached; it must not run.
	d = h.release(t, "base3")
	got := mustResolve(t, d, "tools")
	g.Expect(got.ID).To(Equal("base"))
	g.Expect(got.Image).To(Equal(ref("base3")))
	g.Expect(got.Fallback).To(BeTrue())
}

func TestRemovedAndChangedCustomImagesAreDeletedOnceUnused(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	d := h.release(t, "base1")
	old, next := overlay("base1", "custom1"), overlay("base1", "custom2")
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	mustResolve(t, d, "tools")

	h.inUse[old] = true
	d.Sync(context.Background(), selected(custom("tools", "custom2")))
	g.Expect(mustResolve(t, d, "tools").Image).To(Equal(next))
	g.Expect(h.c.forgot).To(BeEmpty())
	delete(h.inUse, old)
	d.Sync(context.Background(), &contract.CustomProfiles{Live: []string{"tools"}})
	g.Expect(h.c.forgot).To(Equal([]string{old}))

	h.inUse[next] = true
	d.Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(h.c.cached[next]).To(BeTrue())
	g.Expect(d.Current("tools")).To(BeEmpty())
	g.Expect(d.Known()).To(HaveLen(len(profiles.Declared())))
	delete(h.inUse, next)
	// The pending deletion survives a restart.
	h.release(t, "base1").Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(h.c.forgot).To(Equal([]string{old, next}))
}

func TestAnImageRemovedWhileItIsPulledIsDeletedAfterwards(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	image := overlay("base1", "custom1")
	gate := make(chan struct{})
	h.c.gate[image] = gate
	h.c.cached[ref("base1")] = true
	d := h.release(t, "base1")
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	done := make(chan struct{})
	go func() { defer close(done); d.Prepare(context.Background(), "tools") }()
	g.Eventually(func() int { h.c.mu.Lock(); defer h.c.mu.Unlock(); return h.c.pulls[image] }).Should(Equal(1))

	d.Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(h.c.forgot).To(BeEmpty(), "a running pull keeps its reference")
	close(gate)
	g.Eventually(done, time.Second).Should(BeClosed())
	d.Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(h.c.forgot).To(Equal([]string{image}))
}

func TestASharedImageSurvivesTheRemovalOfOneProfile(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	d := h.release(t, "base1")
	shared := overlay("base1", "custom1")
	d.Sync(context.Background(), selected(custom("one", "custom1"), "two"))
	mustResolve(t, d, "one")
	d.Sync(context.Background(), selected(custom("two", "custom1"), "one"))

	// two is defined but has not run yet.
	d.Sync(context.Background(), &contract.CustomProfiles{Live: []string{"two"}})
	g.Expect(h.c.forgot).To(BeEmpty())
	mustResolve(t, d, "two")
	d.Sync(context.Background(), selected(custom("one", "custom1"), "two"))
	mustResolve(t, d, "one")
	d.Sync(context.Background(), &contract.CustomProfiles{Live: []string{"one"}})
	g.Expect(h.c.forgot).To(BeEmpty())
	g.Expect(h.c.cached[shared]).To(BeTrue())

	d.Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(h.c.forgot).To(Equal([]string{shared}))
}

func TestNilSetDeletesNothing(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	d := h.release(t, "base1")
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	mustResolve(t, d, "tools")
	d.Sync(context.Background(), nil)
	g.Expect(h.c.forgot).To(BeEmpty())
	g.Expect(d.Current("tools")).To(Equal(overlay("base1", "custom1")))
}

func TestPinIsIgnoredForCustom(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	d := h.release(t, "base1")
	h.inUse[overlay("base1", "custom1")] = true // still cached after the change
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	mustResolve(t, d, "tools")
	d.Sync(context.Background(), selected(custom("tools", "custom2")))
	mustResolve(t, d, "tools")

	got, err := d.Resolve(context.Background(), "tools", true, profiles.Caps{})
	g.Expect(err).ToNot(HaveOccurred())
	g.Expect(got.Image).To(Equal(overlay("base1", "custom2")))
	g.Expect(got.Pinned).To(BeFalse())
	g.Expect(stateOf(d, "tools").HasPrevious).To(BeFalse())
}

func TestRetryPullsAgainInsideTheBackoff(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	image := overlay("base1", "custom1")
	h.c.cached[ref("base1")] = true
	h.c.failing[image] = errors.New("refused")
	d := h.release(t, "base1")
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	mustResolve(t, d, "tools")
	delete(h.c.failing, image)
	g.Expect(mustResolve(t, d, "tools").Fallback).To(BeTrue())
	g.Expect(h.c.pulls[image]).To(Equal(1))

	d.Retry("nope")
	d.Retry("tools")
	g.Expect(mustResolve(t, d, "tools").Image).To(Equal(image))
	g.Expect(h.c.pulls[image]).To(Equal(2))
}

func TestFailureNoticeHidesTheImageReference(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	image := overlay("base1", "custom1")
	h.c.cached[ref("base1")] = true
	h.c.failing[image] = errors.New("GET " + ref("custom1") + ": refused")
	d := h.release(t, "base1")
	d.Sync(context.Background(), selected(custom("tools", "custom1")))

	got := mustResolve(t, d, "tools")
	g.Expect(got.Notice).To(ContainSubstring("(its image could not be prepared; an administrator can see why in the Sandbox settings)"))
	g.Expect(got.Notice).ToNot(ContainSubstring("reg.example"))
	st := stateOf(d, "tools")
	g.Expect(st.Phase).To(Equal(profiles.PhaseFailed))
	g.Expect(st.Error).To(ContainSubstring(ref("custom1")))

	// Nor does the error, when base cannot be had either.
	delete(h.c.cached, ref("base1"))
	h.c.failing[ref("base1")] = errors.New("disk full")
	_, err := d.Resolve(context.Background(), "tools", false, profiles.Caps{})
	g.Expect(err).To(MatchError(ContainSubstring("disk full")))
	g.Expect(err.Error()).ToNot(ContainSubstring("custom1"))
}

func TestCustomNeedsTheBaseImageOfTheRelease(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	d := h.release(t, "")
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	_, err := d.Resolve(context.Background(), "tools", false, profiles.Caps{})
	g.Expect(err).To(HaveOccurred())
	g.Expect(h.c.pulls).To(BeEmpty())
	st := stateOf(d, "tools")
	g.Expect(st.Phase).To(Equal(profiles.PhaseFailed))
	g.Expect(st.Error).To(Equal("this release has no base image"))
}

func TestCustomOnABackendWithoutImagesFallsBack(t *testing.T) {
	g := NewWithT(t)
	d, err := profiles.New(profiles.Options{DataDir: t.TempDir(), Declared: profiles.Declared(), Images: profiles.Images{"base": ref("base1")},
		Cache: func() (sandbox.ImageCache, error) { return nil, errors.New("host backend") }})
	g.Expect(err).ToNot(HaveOccurred())
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	got := mustResolve(t, d, "tools")
	g.Expect(got.ID).To(Equal("base"))
	g.Expect(got.Fallback).To(BeTrue())
	g.Expect(got.Notice).To(ContainSubstring("tools"))
	g.Expect(stateOf(d, "tools").Phase).To(Equal(profiles.PhaseAbsent))
}
