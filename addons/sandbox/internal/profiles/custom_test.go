package profiles_test

import (
	"context"
	"errors"
	"strings"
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

// ran is a call that is over: it resolved, made its sandbox and let go.
func ran(t *testing.T, d *profiles.Delivery, id string) profiles.Choice {
	t.Helper()
	c := mustResolve(t, d, id)
	if c.Release != nil {
		c.Release()
	}
	return c
}

// sameDigest is the image of digest under another repository name.
func sameDigest(name, digest string) string {
	_, sum, _ := strings.Cut(ref(digest), "@")
	return "reg.example/" + name + "@" + sum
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
	g.Expect(got.Release).ToNot(BeNil())
	got.Release()
	got.Release = nil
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
	ran(t, d, "tools")

	d = h.release(t, "base2")
	d.Sync(context.Background(), set)
	g.Expect(ran(t, d, "tools").Image).To(Equal(overlay("base2", "custom1")))
	g.Expect(h.c.pulls[overlay("base2", "custom1")]).To(Equal(1))
	g.Expect(h.c.forgot).To(ContainElement(overlay("base1", "custom1")))

	h.c.cached[ref("base3")] = true
	h.c.failing[overlay("base3", "custom1")] = errors.New("registry unreachable")
	// Without a Sync the old composite is still cached; it must not run.
	d = h.release(t, "base3")
	got := ran(t, d, "tools")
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
	ran(t, d, "tools")

	h.inUse[old] = true
	d.Sync(context.Background(), selected(custom("tools", "custom2")))
	g.Expect(ran(t, d, "tools").Image).To(Equal(next))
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
	ran(t, d, "one")
	d.Sync(context.Background(), selected(custom("two", "custom1"), "one"))

	// two is defined but has not run yet.
	d.Sync(context.Background(), &contract.CustomProfiles{Live: []string{"two"}})
	g.Expect(h.c.forgot).To(BeEmpty())
	ran(t, d, "two")
	d.Sync(context.Background(), selected(custom("one", "custom1"), "two"))
	ran(t, d, "one")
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
	ran(t, d, "tools")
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
	ran(t, d, "tools")
	d.Sync(context.Background(), selected(custom("tools", "custom2")))
	ran(t, d, "tools")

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
	ran(t, d, "tools")
	delete(h.c.failing, image)
	g.Expect(ran(t, d, "tools").Fallback).To(BeTrue())
	g.Expect(h.c.pulls[image]).To(Equal(1))

	d.Retry("nope")
	d.Retry("tools")
	g.Expect(ran(t, d, "tools").Image).To(Equal(image))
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

	got := ran(t, d, "tools")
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
	got := ran(t, d, "tools")
	g.Expect(got.ID).To(Equal("base"))
	g.Expect(got.Fallback).To(BeTrue())
	g.Expect(got.Notice).To(ContainSubstring("tools"))
	g.Expect(stateOf(d, "tools").Phase).To(Equal(profiles.PhaseAbsent))
}

// pulling starts a call for id and returns once its image is being pulled.
func pulling(g *WithT, h *customHost, d *profiles.Delivery, ctx context.Context, id, image string) <-chan profiles.Choice {
	out := make(chan profiles.Choice, 1)
	go func() {
		c, _ := d.Resolve(ctx, id, false, profiles.Caps{})
		out <- c
	}()
	g.Eventually(func() int { h.c.mu.Lock(); defer h.c.mu.Unlock(); return h.c.pulls[image] }).Should(Equal(1))
	return out
}

func TestACallKeepsItsImageUntilItReleasesIt(t *testing.T) {
	for name, set := range map[string]*contract.CustomProfiles{
		"removed": {},
		"changed": selected(custom("tools", "custom2")),
	} {
		g := NewWithT(t)
		h := &customHost{c: newCache(), inUse: map[string]bool{}}
		image := overlay("base1", "custom1")
		gate := make(chan struct{})
		h.c.gate[image] = gate
		d := h.release(t, "base1")
		d.Sync(context.Background(), selected(custom("tools", "custom1")))
		call := pulling(g, h, d, context.Background(), "tools", image)
		d.Sync(context.Background(), set)
		close(gate)

		var got profiles.Choice
		g.Eventually(call).Should(Receive(&got), name)
		g.Expect(got.Image).To(Equal(image), name)
		// A call from elsewhere sweeps while the sandbox is being made.
		d.Sync(context.Background(), &contract.CustomProfiles{Live: set.Live})
		g.Expect(h.c.forgot).To(BeEmpty(), name)
		g.Expect(h.c.cached[image]).To(BeTrue(), name)

		g.Expect(got.Release).ToNot(BeNil(), name)
		got.Release()
		got.Release() // once is enough, twice does no harm
		d.Sync(context.Background(), &contract.CustomProfiles{Live: set.Live})
		g.Expect(h.c.forgot).To(Equal([]string{image}), name)
	}
}

func TestOneDigestUnderTwoNamesIsOneImage(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	d := h.release(t, "base1")
	one, two := custom("one", "custom1"), custom("two", "custom1")
	two.Image = sameDigest("mirror", "custom1")
	first := ociimage.OverlayRef(ref("base1"), one.Image)
	second := ociimage.OverlayRef(ref("base1"), two.Image)

	// A rename: one goes and two, under another repository name, takes over.
	d.Sync(context.Background(), selected(one))
	ran(t, d, "one")
	d.Sync(context.Background(), selected(two))
	g.Expect(h.c.forgot).To(BeEmpty())
	ran(t, d, "two")
	g.Expect(h.c.forgot).To(BeEmpty())

	// Both, and the removal of one.
	d.Sync(context.Background(), selected(one, "two"))
	ran(t, d, "one")
	d.Sync(context.Background(), &contract.CustomProfiles{Live: []string{"two"}})
	g.Expect(h.c.forgot).To(BeEmpty())

	// A sandbox that still runs the other name holds the entry.
	h.inUse[first] = true
	d.Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(h.c.forgot).To(BeEmpty())
	delete(h.inUse, first)
	d.Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(h.c.forgot).To(HaveLen(1), "one entry, one deletion")
	g.Expect(h.c.forgot[0]).To(BeElementOf(first, second))
}

func TestAnImageThatIsBeingDeletedIsWaitedFor(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	old := overlay("base1", "custom1")
	deleting, finish := make(chan struct{}), make(chan struct{})
	d := newDelivery(t, h.c, profiles.Images{"base": ref("base1")}, func(o *profiles.Options) {
		o.ForgetOld = func(ctx context.Context, image string) error {
			close(deleting)
			<-finish
			return h.c.ForgetImage(ctx, image)
		}
	})
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	ran(t, d, "tools")
	synced := make(chan struct{})
	go func() { defer close(synced); d.Sync(context.Background(), selected(custom("tools", "custom2"))) }()
	g.Eventually(deleting).Should(BeClosed())

	// The administrator puts the old image back while it is being deleted.
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	call := make(chan profiles.Choice, 1)
	go func() {
		c, _ := d.Resolve(context.Background(), "tools", false, profiles.Caps{})
		call <- c
	}()
	g.Consistently(call, 100*time.Millisecond).ShouldNot(Receive())
	close(finish)

	var got profiles.Choice
	g.Eventually(call).Should(Receive(&got))
	g.Eventually(synced).Should(BeClosed())
	g.Expect(got.Image).To(Equal(old))
	g.Expect(h.c.cached[old]).To(BeTrue())
	g.Expect(h.c.pulls[old]).To(Equal(2))
}

func TestTheNoticeSaysWhyWithoutNamingTheImage(t *testing.T) {
	const failed = "its image could not be prepared; an administrator can see why in the Sandbox settings"
	g := NewWithT(t)
	h := newHost()
	image := overlay("base1", "custom1")
	h.c.cached[ref("base1")] = true
	gate := make(chan struct{})
	h.c.gate[image] = gate
	defer close(gate)
	d := newDelivery(t, h.c, profiles.Images{"base": ref("base1")}, func(o *profiles.Options) { o.WaitBudget = 30 * time.Millisecond })
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	check := func(notice, reason string) {
		g.Expect(notice).To(ContainSubstring("(" + reason + ")"))
		g.Expect(notice).ToNot(ContainSubstring(failed))
		g.Expect(notice).ToNot(ContainSubstring("reg.example"))
	}
	check(ran(t, d, "tools").Notice, "it is still being prepared")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := d.Resolve(ctx, "tools", false, profiles.Caps{})
	g.Expect(err).ToNot(HaveOccurred())
	check(got.Notice, "it is still being prepared")

	host, err := profiles.New(profiles.Options{DataDir: t.TempDir(), Declared: profiles.Declared(),
		Cache: func() (sandbox.ImageCache, error) { return nil, errors.New("host backend") }})
	g.Expect(err).ToNot(HaveOccurred())
	host.Sync(context.Background(), selected(custom("tools", "custom1")))
	check(mustResolve(t, host, "tools").Notice, "this backend runs no custom profiles")
}

func TestSyncRefusesADefinitionItCannotTrust(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	d := h.release(t, "base1")
	for _, image := range []string{"", "reg.example/tools:latest", "oci-layout:" + ref("x"), "overlay:" + ref("x")} {
		p := custom("tools", "custom1")
		p.Image = image
		d.Sync(context.Background(), selected(p))
		g.Expect(d.Current("tools")).To(BeEmpty(), image)
	}
	d.Sync(context.Background(), selected(custom("Bad ID", "custom1")))
	g.Expect(d.Known()).To(HaveLen(len(profiles.Declared())))
	g.Expect(h.c.pulls).To(BeEmpty())
}

func TestARefusedDefinitionDoesNotLeaveTheOldImageRunning(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	d := h.release(t, "base1")
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	ran(t, d, "tools")
	p := custom("tools", "custom1")
	p.Image = "reg.example/tools:latest"
	d.Sync(context.Background(), selected(p))
	g.Expect(d.Current("tools")).To(BeEmpty())
	g.Expect(ran(t, d, "tools").Fallback).To(BeTrue())
}

func TestSyncKeepsAtMostFiveCustomProfiles(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	d := h.release(t, "base1")
	live := []string{"p1", "p2", "p3", "p4", "p5", "p6"}
	for _, id := range live {
		p := custom(id, id)
		d.Sync(context.Background(), &contract.CustomProfiles{Selected: &p, Live: live})
	}
	g.Expect(d.Known()).To(HaveLen(len(profiles.Declared()) + 5))
	g.Expect(d.Current("p6")).To(BeEmpty())
	// A removed profile makes room, also in the call that adds the next one.
	p := custom("p6", "p6")
	d.Sync(context.Background(), &contract.CustomProfiles{Selected: &p, Live: live[1:]})
	g.Expect(d.Current("p6")).NotTo(BeEmpty())
	g.Expect(d.Current("p1")).To(BeEmpty())
}

func TestSyncLaterTakesTheDefinitionsBeforeItDeletes(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	entered, gate := make(chan context.Context, 1), make(chan struct{})
	images := profiles.Images{"base": ref("base1")}
	d := newDelivery(t, h.c, images, func(o *profiles.Options) {
		o.ForgetOld = func(ctx context.Context, _ string) error {
			entered <- ctx
			<-gate
			return nil
		}
	})
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	ran(t, d, "tools")

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // a turn that was cancelled
	returned := make(chan struct{})
	go func() {
		d.SyncLater(ctx, selected(custom("next", "custom2")))
		close(returned)
	}()
	g.Eventually(returned).Should(BeClosed(), "it waited for the deletion")
	g.Expect(d.Current("tools")).To(BeEmpty())
	g.Expect(d.Current("next")).To(Equal(overlay("base1", "custom2")))

	var deleting context.Context
	g.Eventually(entered).Should(Receive(&deleting))
	g.Expect(deleting.Err()).NotTo(HaveOccurred(), "the entry is no longer pending, so the deletion must run")

	// The deletion still holds its entry: the same image waits for it.
	d.Sync(context.Background(), selected(custom("tools", "custom1"), "next"))
	resolved := make(chan profiles.Choice, 1)
	go func() {
		c, _ := d.Resolve(context.Background(), "tools", false, profiles.Caps{})
		resolved <- c
	}()
	g.Consistently(resolved, 100*time.Millisecond).ShouldNot(Receive(), "it ran an image under its deletion")
	close(gate)
	var c profiles.Choice
	g.Eventually(resolved).Should(Receive(&c))
	g.Expect(c.Fallback).To(BeFalse())
}

func TestAFailedDeletionStaysPending(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	images := profiles.Images{"base": ref("base1")}
	var o profiles.Options
	d := newDelivery(t, h.c, images, func(opts *profiles.Options) { o = *opts })
	old := overlay("base1", "custom1")
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	ran(t, d, "tools")
	h.c.forgetErr = errors.New("input/output error")
	d.Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(h.c.forgot).To(BeEmpty())

	// A restart keeps it pending, and the next sweep deletes it.
	again, err := profiles.New(o)
	g.Expect(err).ToNot(HaveOccurred())
	h.c.forgetErr = nil
	again.Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(h.c.forgot).To(Equal([]string{old}))
	again.Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(h.c.forgot).To(HaveLen(1), "it is no longer pending")
}

func TestAnInterruptedDeletionIsRetriedAfterARestart(t *testing.T) {
	g := NewWithT(t)
	h := newHost()
	var o profiles.Options
	d := newDelivery(t, h.c, profiles.Images{"base": ref("base1")}, func(opts *profiles.Options) { o = *opts })
	d.Sync(context.Background(), selected(custom("tools", "custom1")))
	ran(t, d, "tools")
	stopped := make(chan struct{})
	h.c.forgetGate, h.c.forgetEntered = stopped, make(chan struct{}, 1)
	done := make(chan struct{})
	go func() { defer close(done); d.Sync(context.Background(), &contract.CustomProfiles{}) }()
	defer func() { close(stopped); <-done }()

	g.Eventually(h.c.forgetEntered).Should(Receive())

	// The first process never finishes: a second one reads what it saved.
	next := newCache()
	o.Cache = func() (sandbox.ImageCache, error) { return next, nil }
	again, err := profiles.New(o)
	g.Expect(err).ToNot(HaveOccurred())
	again.Sync(context.Background(), &contract.CustomProfiles{})
	g.Expect(next.forgot).To(Equal([]string{overlay("base1", "custom1")}))
}
