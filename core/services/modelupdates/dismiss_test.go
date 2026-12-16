package modelupdates_test

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/modelupdates"
)

var _ = Describe("Leaving a model untracked", func() {
	var (
		f   *fixture
		svc *modelupdates.Service
	)

	// legacy rewrites the gallery file the way a release without origins
	// wrote it.
	legacy := func(name string) {
		sc, err := gallery.ReadSidecar(f.dir, name)
		Expect(err).ToNot(HaveOccurred())
		sc.Version, sc.Origin, sc.Managed, sc.ConfigSHA256 = 0, nil, nil, ""
		Expect(gallery.WriteSidecar(f.dir, name, sc)).To(Succeed())
	}

	BeforeEach(func() {
		f = newFixture()
		f.publish(tinyEntry(f, f.weights("tiny.gguf", "v1")))
		f.install("tiny")
		legacy("tiny")
		svc = f.service(modelupdates.Options{})
	})

	It("flags a dismissed legacy model, keeps it out of the models that need a person, and restores it", func() {
		Expect(itemOf(svc.Snapshot(context.Background()), "tiny").Dismissed).To(BeFalse())

		res, err := svc.SetDismissed([]string{"tiny"}, true)
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Changed).To(Equal([]string{"tiny"}))
		Expect(res.Skipped).To(BeEmpty())

		snap := svc.Snapshot(context.Background())
		it := itemOf(snap, "tiny")
		Expect(it.Dismissed).To(BeTrue())
		Expect(it.State).To(Equal(modelupdates.StateUnknown))
		Expect(modelupdates.NeedingPerson(snap.Items)).To(BeEmpty())

		By("reading the list from another service over the same directory, as a second frontend does")
		Expect(itemOf(f.service(modelupdates.Options{}).Snapshot(context.Background()), "tiny").Dismissed).To(BeTrue())

		res, err = svc.SetDismissed([]string{"tiny"}, false)
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Changed).To(Equal([]string{"tiny"}))
		Expect(itemOf(svc.Snapshot(context.Background()), "tiny").Dismissed).To(BeFalse())
	})

	It("skips what cannot be dismissed and still applies the rest", func() {
		other := tinyEntry(f, f.weights("other.gguf", "v1"))
		other.Name = "other"
		f.publish(tinyEntry(f, f.weights("tiny.gguf", "v1")), other)
		f.install("other")
		res, err := svc.SetDismissed([]string{"other", "tiny", "missing"}, true)
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Changed).To(Equal([]string{"tiny"}))
		Expect(res.Skipped).To(ConsistOf("other", "missing"))
		Expect(itemOf(svc.Snapshot(context.Background()), "other").Dismissed).To(BeFalse())
	})

	It("ignores a stale entry once the model records its origin", func() {
		_, err := svc.SetDismissed([]string{"tiny"}, true)
		Expect(err).ToNot(HaveOccurred())
		u := &modelupdates.Upgrader{SystemState: f.systemState, ListGallery: f.list}
		_, err = u.Adopt(context.Background(), modelupdates.AdoptRequest{Name: "tiny"})
		Expect(err).ToNot(HaveOccurred())
		Expect(itemOf(svc.Snapshot(context.Background()), "tiny").Dismissed).To(BeFalse())
	})

	It("keeps the list in a dotfile the config loader ignores", func() {
		_, err := svc.SetDismissed([]string{"tiny"}, true)
		Expect(err).ToNot(HaveOccurred())
		_, err = os.Stat(filepath.Join(f.dir, modelupdates.DismissedFileName))
		Expect(err).ToNot(HaveOccurred())
		Expect(modelupdates.DismissedFileName).To(HavePrefix("."))
	})

	It("restores a name that is not listed as skipped", func() {
		res, err := svc.SetDismissed([]string{"tiny"}, false)
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Changed).To(BeEmpty())
		Expect(res.Skipped).To(Equal([]string{"tiny"}))
	})
})
