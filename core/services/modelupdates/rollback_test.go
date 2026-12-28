package modelupdates_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/modelupdates"
	"github.com/mudler/LocalAI/pkg/downloader"
)

var _ = Describe("Rolling a model back", func() {
	var (
		f         *fixture
		ctx       context.Context
		rt        *fakeRuntime
		u         *modelupdates.Upgrader
		downloads int
	)

	read := func(name string) string {
		GinkgoHelper()
		data, err := os.ReadFile(filepath.Join(f.dir, name))
		Expect(err).ToNot(HaveOccurred())
		return string(data)
	}
	write := func(name, data string) {
		GinkgoHelper()
		Expect(os.WriteFile(filepath.Join(f.dir, name), []byte(data), 0600)).To(Succeed())
	}
	sidecar := func() *gallery.ModelConfig {
		GinkgoHelper()
		sc, err := gallery.ReadSidecar(f.dir, "tiny")
		Expect(err).ToNot(HaveOccurred())
		return sc
	}
	previous := func() *modelupdates.PreviousModel {
		GinkgoHelper()
		p, err := u.PreviousVersion(ctx, "tiny")
		Expect(err).ToNot(HaveOccurred())
		return p
	}
	oldFiles := func() []string {
		GinkgoHelper()
		var out []string
		entries, err := os.ReadDir(f.dir)
		Expect(err).ToNot(HaveOccurred())
		for _, e := range entries {
			if strings.Contains(e.Name(), ".prev-") || strings.Contains(e.Name(), ".next") {
				out = append(out, e.Name())
			}
		}
		return out
	}
	upgrade := func(op, content string) {
		GinkgoHelper()
		f.publish(tinyEntry(f, f.weights("tiny.gguf", content)))
		Expect(u.Upgrade(ctx, modelupdates.Request{OpID: op, Name: "tiny"})).To(Succeed())
	}
	rollBack := func(op string) error {
		return u.RollBack(ctx, modelupdates.Request{OpID: op, Name: "tiny"})
	}

	BeforeEach(func() {
		f = newFixture()
		ctx = context.Background()
		rt = newRuntime("tiny")
		rt.dir = f.dir
		downloads = 0
		u = &modelupdates.Upgrader{SystemState: f.systemState, ListGallery: f.list, Runtime: rt, ContentLength: func(context.Context, string) int64 { return 2 },
			Download: func(ctx context.Context, tasks []downloader.FileTask, st func(string, string, string, float64)) error {
				downloads += len(tasks)
				return downloader.DownloadFilesWithContext(ctx, tasks, st)
			}}
		f.publish(tinyEntry(f, f.weights("tiny.gguf", "v1")))
		f.install("tiny")
	})

	It("puts the config and the files of before the update back without a download, and can be undone", func() {
		write("tiny.yaml", read("tiny.yaml")+"threads: 3\n")
		before, digest := read("tiny.yaml"), sidecar().Origin.EntryDigest
		upgrade("op-1", "v2")
		updated := read("tiny.yaml")

		p := previous()
		Expect(p.Reason).To(BeEmpty())
		Expect(p.ChangeID).To(Equal("op-1"))
		Expect(p.Version).To(Equal(digest))
		Expect(p.Size).To(BeEquivalentTo(2))
		Expect(p.Download).To(BeFalse())
		Expect(p.ConfigEdited).To(BeFalse())

		Expect(rollBack("op-2")).To(Succeed())
		Expect(downloads).To(Equal(1), "only the update downloaded")
		Expect(read("tiny.yaml")).To(Equal(before))
		Expect(read("tiny.gguf")).To(Equal("v1"))
		Expect(rt.version["tiny"]).To(Equal("v1"), "the old version runs")
		sc := sidecar()
		Expect(sc.Origin.EntryDigest).To(Equal(digest))
		Expect(sc.Hold).To(BeTrue())
		Expect(sc.Upgrade.Rollback).To(BeTrue())
		Expect(oldFiles()).To(HaveLen(1), "one previous version")
		p = previous()
		Expect(p.ChangeID).To(Equal("op-2"))
		Expect(p.Newer).To(BeTrue())
		Expect(p.Held).To(BeTrue())

		Expect(u.Upgrade(ctx, modelupdates.Request{Name: "tiny"})).To(MatchError(modelupdates.ErrHeld))

		Expect(rollBack("op-3")).To(Succeed())
		Expect(read("tiny.gguf")).To(Equal("v2"))
		Expect(read("tiny.yaml")).To(Equal(updated))
		Expect(sidecar().Hold).To(BeFalse(), "undoing the roll back ends its hold")
		Expect(downloads).To(Equal(1))
		Expect(previous().Newer).To(BeFalse())

		Expect(rollBack("op-4")).To(Succeed())
		Expect(read("tiny.gguf")).To(Equal("v1"))
		Expect(sidecar().Hold).To(BeTrue())
	})

	It("lets a person upgrade a rolled-back model, which ends the hold once it is confirmed", func() {
		upgrade("op-1", "v2")
		Expect(rollBack("op-2")).To(Succeed())
		Expect(sidecar().HeldByRollback).To(BeTrue())
		Expect(modelupdates.CheckRequest(u, nil, modelupdates.Request{Name: "tiny"})).To(MatchError(modelupdates.ErrHeld))
		Expect(modelupdates.CheckRequest(u, nil, modelupdates.Request{Name: "tiny", EndHold: true})).To(Succeed())

		rt.loadFails = 1
		Expect(u.Upgrade(ctx, modelupdates.Request{Name: "tiny", EndHold: true})).NotTo(Succeed())
		Expect(read("tiny.gguf")).To(Equal("v1"))
		Expect(sidecar().Hold).To(BeTrue(), "a failed upgrade leaves the hold")
		Expect(sidecar().HeldByRollback).To(BeTrue())

		Expect(u.Upgrade(ctx, modelupdates.Request{Name: "tiny", Retry: true})).To(Succeed(), "a retry ends the hold like the first try")
		Expect(read("tiny.gguf")).To(Equal("v2"))
		Expect(sidecar().Hold).To(BeFalse())
		Expect(sidecar().HeldByRollback).To(BeFalse())
	})

	It("keeps the operator state, and says that later edits are undone", func() {
		before := read("tiny.yaml")
		upgrade("op-1", "v2")
		write("tiny.yaml", read("tiny.yaml")+"threads: 9\npinned: true\n")
		Expect(previous().ConfigEdited).To(BeTrue())
		Expect(rollBack("op-2")).To(Succeed())
		Expect(read("tiny.yaml")).To(ContainSubstring("pinned: true"))
		Expect(read("tiny.yaml")).ToNot(ContainSubstring("threads"))
		Expect(read("tiny.yaml")).ToNot(Equal(before))
	})

	It("keeps the current version, and the kept one, when the old one does not load", func() {
		upgrade("op-1", "v2")
		updated := read("tiny.yaml")
		rt.loadFails = 1
		Expect(rollBack("op-2")).To(HaveOccurred())
		Expect(read("tiny.gguf")).To(Equal("v2"))
		Expect(read("tiny.yaml")).To(Equal(updated))
		Expect(rt.version["tiny"]).To(Equal("v2"))
		sc := sidecar()
		Expect(sc.Hold).To(BeFalse())
		Expect(sc.Upgrade.Phase).To(Equal(gallery.PhaseRolledBack))
		Expect(previous().Reason).To(BeEmpty())
		Expect(previous().ChangeID).To(Equal("op-1"))

		svc := f.service(modelupdates.Options{})
		Expect(itemOf(svc.CheckNow(ctx), "tiny").State).To(Equal(modelupdates.StateUpToDate), "not a failed upgrade to retry")
		Expect(u.Upgrade(ctx, modelupdates.Request{Name: "tiny", Retry: true})).To(MatchError(modelupdates.ErrNothingFailed))
		Expect(rollBack("op-3")).To(Succeed())
		Expect(read("tiny.gguf")).To(Equal("v1"))
	})

	for step := 1; step <= 3; step++ {
		It("recovers the current version after a crash at commit step "+string(rune('0'+step)), func() {
			upgrade("op-1", "v2")
			updated := read("tiny.yaml")
			u.FS = &crashFS{at: step}
			func() {
				defer func() { Expect(recover()).To(Equal(crash{})) }()
				_ = rollBack("op-2")
			}()
			u = &modelupdates.Upgrader{SystemState: f.systemState, ListGallery: f.list, Runtime: rt}
			_, err := u.Recover(ctx, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(read("tiny.gguf")).To(Equal("v2"))
			Expect(read("tiny.yaml")).To(Equal(updated))
			Expect(sidecar().Hold).To(BeFalse())
			Expect(previous().Reason).To(BeEmpty(), "the kept version was not lost")
			Expect(rollBack("op-3")).To(Succeed())
			Expect(read("tiny.gguf")).To(Equal("v1"))
		})
	}

	It("keeps one previous version", func() {
		upgrade("op-1", "v2")
		upgrade("op-2", "v3")
		Expect(oldFiles()).To(HaveLen(1))
		Expect(rollBack("op-3")).To(Succeed())
		Expect(read("tiny.gguf")).To(Equal("v2"))
	})

	It("does not download again a version that is still kept", func() {
		upgrade("op-1", "v2")
		Expect(rollBack("op-2")).To(Succeed())
		Expect(u.SetHold(ctx, "tiny", false)).To(Succeed())
		Expect(u.Upgrade(ctx, modelupdates.Request{OpID: "op-3", Name: "tiny"})).To(Succeed())
		Expect(read("tiny.gguf")).To(Equal("v2"))
		Expect(downloads).To(Equal(1))
		Expect(previous().ChangeID).To(Equal("op-3"))
	})

	It("downloads a kept file that is gone, only while the gallery source still has it", func() {
		upgrade("op-1", "v2")
		gone := sidecar().Upgrade.RetainedFiles[0]
		Expect(os.Remove(filepath.Join(f.dir, gone))).To(Succeed())
		// The address of the old file serves the new one.
		Expect(previous().Reason).To(Equal(modelupdates.NoRollbackFiles))
		var refused *modelupdates.ErrNoRollback
		Expect(errors.As(rollBack("op-2"), &refused)).To(BeTrue())
		Expect(read("tiny.gguf")).To(Equal("v2"))
	})

	It("downloads a kept file that is gone and has an address of its own", func() {
		old := f.weights("tiny-v2.gguf", "v2")
		old.Filename = "tiny.gguf"
		f.publish(tinyEntry(f, old))
		Expect(u.Upgrade(ctx, modelupdates.Request{OpID: "op-1", Name: "tiny"})).To(Succeed())
		upgrade("op-2", "v3")
		Expect(os.Remove(filepath.Join(f.dir, sidecar().Upgrade.RetainedFiles[0]))).To(Succeed())
		p := previous()
		Expect(p.Reason).To(BeEmpty())
		Expect(p.Download).To(BeTrue())
		Expect(p.DownloadSize).To(BeEquivalentTo(2))
		downloads = 0
		Expect(rollBack("op-3")).To(Succeed())
		Expect(downloads).To(Equal(1))
		Expect(read("tiny.gguf")).To(Equal("v2"))
	})

	It("is not offered when the source of a missing file does not answer", func() {
		old := f.weights("tiny-v2.gguf", "v2")
		old.Filename = "tiny.gguf"
		f.publish(tinyEntry(f, old))
		Expect(u.Upgrade(ctx, modelupdates.Request{OpID: "op-1", Name: "tiny"})).To(Succeed())
		upgrade("op-2", "v3")
		Expect(os.Remove(filepath.Join(f.dir, sidecar().Upgrade.RetainedFiles[0]))).To(Succeed())
		u.ContentLength = func(context.Context, string) int64 { return 0 }
		Expect(previous().Reason).To(Equal(modelupdates.NoRollbackFiles))
	})

	It("keeps nothing when keeping is off", func() {
		u.KeepPrevious = func() bool { return false }
		upgrade("op-1", "v2")
		Expect(previous()).To(BeNil())
		Expect(oldFiles()).To(BeEmpty())
		Expect(rollBack("op-2")).To(MatchError(gallery.ErrNoPreviousVersion))
	})

	It("has nothing left after the old version was removed, or the model", func() {
		upgrade("op-1", "v2")
		_, err := u.RemoveOldVersion(ctx, "tiny")
		Expect(err).ToNot(HaveOccurred())
		Expect(previous()).To(BeNil())

		upgrade("op-2", "v3")
		Expect(gallery.DeleteModelFromSystem(f.systemState, "tiny")).To(Succeed())
		Expect(oldFiles()).To(BeEmpty())
	})

	It("lists the files an older release kept, which can only be deleted", func() {
		upgrade("op-1", "v2")
		sc := sidecar()
		sc.Kept = nil
		Expect(gallery.WriteSidecar(f.dir, "tiny", sc)).To(Succeed())
		Expect(previous().Reason).To(Equal(modelupdates.NoRollbackRecord))
		list, err := u.PreviousVersions(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(list).To(HaveLen(1))
	})
})
