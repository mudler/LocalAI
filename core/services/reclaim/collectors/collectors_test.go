package collectors_test

import (
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/reclaim/collectors"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// write creates a file of size bytes whose modification time is age ago.
func write(path string, size int, age time.Duration) {
	GinkgoHelper()
	Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
	Expect(os.WriteFile(path, make([]byte, size), 0o600)).To(Succeed())
	mtime := time.Now().Add(-age)
	Expect(os.Chtimes(path, mtime, mtime)).To(Succeed())
}

func byID(items []reclaim.Item) map[string]reclaim.Item {
	m := map[string]reclaim.Item{}
	for _, it := range items {
		m[it.ID] = it
	}
	return m
}

var _ = Describe("outputs collector", func() {
	var (
		ctx  = context.Background()
		root string
	)

	BeforeEach(func() { root = GinkgoT().TempDir() })

	It("serves the outputs category", func() {
		c := collectors.NewOutputs([]string{root})
		Expect(c.Category()).To(Equal(reclaim.CategoryOutputs))
		Expect(c.DiskPath()).To(Equal(root))
	})

	It("names a file by its path below the directory, not by the absolute path", func() {
		Expect(os.MkdirAll(filepath.Join(root, "audio"), 0o755)).To(Succeed())
		f := filepath.Join(root, "audio", "a.wav")
		Expect(os.WriteFile(f, []byte("x"), 0o644)).To(Succeed())
		old := time.Now().Add(-time.Hour)
		Expect(os.Chtimes(f, old, old)).To(Succeed())
		items, err := collectors.NewOutputs([]string{root}).Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(items).To(HaveLen(1))
		Expect(items[0].ID).To(Equal(f))
		Expect(items[0].Name).To(Equal("audio/a.wav"))
	})

	It("falls back to the nearest existing parent for a directory that is not created yet", func() {
		c := collectors.NewOutputs([]string{filepath.Join(root, "not", "yet", "created")})
		Expect(c.DiskPath()).To(Equal(root))
	})

	It("lists nothing for an empty or a missing directory", func() {
		items, err := collectors.NewOutputs([]string{root, filepath.Join(root, "missing")}).Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(items).To(BeEmpty())
		Expect(items).ToNot(BeNil())
	})

	It("lists every file below the directory with size and modification time", func() {
		write(filepath.Join(root, "audio", "a.wav"), 100, 2*time.Hour)
		write(filepath.Join(root, "images", "b.png"), 2000, 3*time.Hour)
		write(filepath.Join(root, "videos", "c.mp4"), 30, 4*time.Hour)
		write(filepath.Join(root, "3d", "d.glb"), 5, 5*time.Hour)
		write(filepath.Join(root, "top.bin"), 7, 6*time.Hour)

		items, err := collectors.NewOutputs([]string{root}).Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(items).To(HaveLen(5))

		got := byID(items)
		a := got[filepath.Join(root, "audio", "a.wav")]
		Expect(a.Size).To(Equal(int64(100)))
		Expect(a.Protected).To(BeFalse())
		Expect(a.LastUsed).To(BeTemporally("~", time.Now().Add(-2*time.Hour), time.Second))
		Expect(got[filepath.Join(root, "images", "b.png")].Size).To(Equal(int64(2000)))
		Expect(got[filepath.Join(root, "top.bin")].LastUsed.IsZero()).To(BeFalse())
	})

	It("protects files inside the grace period and no others", func() {
		write(filepath.Join(root, "audio", "fresh.wav"), 1, 30*time.Second)
		write(filepath.Join(root, "audio", "old.wav"), 1, 11*time.Minute)

		got := byID(mustItems(collectors.NewOutputs([]string{root}).Items(ctx)))
		Expect(got[filepath.Join(root, "audio", "fresh.wav")].Protected).To(BeTrue())
		Expect(got[filepath.Join(root, "audio", "old.wav")].Protected).To(BeFalse())
	})

	It("takes a custom grace period and an in-use check", func() {
		write(filepath.Join(root, "a"), 1, 5*time.Minute)
		write(filepath.Join(root, "b"), 1, 5*time.Hour)
		c := collectors.NewOutputs([]string{root},
			collectors.WithGracePeriod(time.Minute),
			collectors.WithInUse(func(p string) bool { return p == filepath.Join(root, "b") }))
		got := byID(mustItems(c.Items(ctx)))
		Expect(got[filepath.Join(root, "a")].Protected).To(BeFalse())
		Expect(got[filepath.Join(root, "b")].Protected).To(BeTrue())
	})

	It("skips symlinks to files and to directories", func() {
		outside := GinkgoT().TempDir()
		write(filepath.Join(outside, "secret.txt"), 9, time.Hour)
		Expect(os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "link.txt"))).To(Succeed())
		Expect(os.Symlink(outside, filepath.Join(root, "linkdir"))).To(Succeed())
		write(filepath.Join(root, "real.wav"), 1, time.Hour)

		items := mustItems(collectors.NewOutputs([]string{root}).Items(ctx))
		Expect(items).To(HaveLen(1))
		Expect(items[0].ID).To(Equal(filepath.Join(root, "real.wav")))
	})

	It("follows a configured directory that is itself a symlink", func() {
		real := GinkgoT().TempDir()
		write(filepath.Join(real, "a.wav"), 1, time.Hour)
		link := filepath.Join(GinkgoT().TempDir(), "generated")
		Expect(os.Symlink(real, link)).To(Succeed())

		c := collectors.NewOutputs([]string{link})
		items := mustItems(c.Items(ctx))
		Expect(items).To(HaveLen(1))
		Expect(c.Delete(ctx, items[0])).To(Succeed())
		Expect(filepath.Join(real, "a.wav")).ToNot(BeAnExistingFile())
	})

	It("deletes a file and tolerates one that is already gone", func() {
		p := filepath.Join(root, "audio", "a.wav")
		write(p, 10, time.Hour)
		c := collectors.NewOutputs([]string{root})
		item := mustItems(c.Items(ctx))[0]

		Expect(c.Delete(ctx, item)).To(Succeed())
		Expect(p).ToNot(BeAnExistingFile())
		Expect(c.Delete(ctx, item)).To(Succeed())
	})

	It("refuses paths outside the directories", func() {
		outside := GinkgoT().TempDir()
		victim := filepath.Join(outside, "victim.txt")
		write(victim, 1, time.Hour)
		c := collectors.NewOutputs([]string{root})

		Expect(c.Delete(ctx, reclaim.Item{ID: victim})).ToNot(Succeed())
		Expect(c.Delete(ctx, reclaim.Item{ID: filepath.Join(root, "..", filepath.Base(outside), "victim.txt")})).ToNot(Succeed())
		Expect(c.Delete(ctx, reclaim.Item{ID: "victim.txt"})).ToNot(Succeed())
		Expect(c.Delete(ctx, reclaim.Item{ID: ""})).ToNot(Succeed())
		Expect(c.Delete(ctx, reclaim.Item{ID: root})).ToNot(Succeed())
		Expect(victim).To(BeAnExistingFile())
	})

	It("refuses a path that escapes through a symlinked directory", func() {
		outside := GinkgoT().TempDir()
		victim := filepath.Join(outside, "victim.txt")
		write(victim, 1, time.Hour)
		Expect(os.Symlink(outside, filepath.Join(root, "escape"))).To(Succeed())

		err := collectors.NewOutputs([]string{root}).Delete(ctx, reclaim.Item{ID: filepath.Join(root, "escape", "victim.txt")})
		Expect(err).To(HaveOccurred())
		Expect(victim).To(BeAnExistingFile())
	})

	It("removes a symlink file never, and a directory never", func() {
		outside := GinkgoT().TempDir()
		victim := filepath.Join(outside, "victim.txt")
		write(victim, 1, time.Hour)
		link := filepath.Join(root, "link.txt")
		Expect(os.Symlink(victim, link)).To(Succeed())
		Expect(os.MkdirAll(filepath.Join(root, "sub"), 0o750)).To(Succeed())
		c := collectors.NewOutputs([]string{root})

		Expect(c.Delete(ctx, reclaim.Item{ID: link})).ToNot(Succeed())
		Expect(c.Delete(ctx, reclaim.Item{ID: filepath.Join(root, "sub")})).ToNot(Succeed())
		Expect(victim).To(BeAnExistingFile())
		Expect(filepath.Join(root, "sub")).To(BeADirectory())
	})

	It("stops when the context is cancelled", func() {
		write(filepath.Join(root, "a"), 1, time.Hour)
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_, err := collectors.NewOutputs([]string{root}).Items(cctx)
		Expect(err).To(MatchError(context.Canceled))
	})

	It("builds the directory list from the generated content directory", func() {
		Expect(collectors.GeneratedDirs("")).To(BeEmpty())
		Expect(collectors.GeneratedDirs(root + "/")).To(Equal([]string{root}))
	})
})

var _ = Describe("staging collector", func() {
	var (
		ctx      = context.Background()
		staging  string
		cacheTmp string
	)

	BeforeEach(func() {
		staging = GinkgoT().TempDir()
		cacheTmp = filepath.Join(GinkgoT().TempDir(), "staging-tmp")
	})

	It("serves the staging category", func() {
		c := collectors.NewStaging([]string{staging})
		Expect(c.Category()).To(Equal(reclaim.CategoryStaging))
		Expect(c.DiskPath()).To(Equal(staging))
	})

	It("lists nothing for empty and missing directories", func() {
		items, err := collectors.NewStaging([]string{staging, cacheTmp}).Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(items).To(BeEmpty())
	})

	It("lists only output temp files, directly in the directories", func() {
		write(filepath.Join(staging, "localai-output-123.tmp"), 100, 8*time.Hour)
		write(filepath.Join(cacheTmp, "localai-staging-9.tmp"), 50, 7*time.Hour)
		// Not matching: model files, request inputs, other prefixes, wrong suffix,
		// and a matching name below a subdirectory.
		write(filepath.Join(staging, "model.gguf"), 1000, 90*time.Hour)
		write(filepath.Join(staging, "localai-output-123.txt"), 1, 8*time.Hour)
		write(filepath.Join(staging, "other-output-1.tmp"), 1, 8*time.Hour)
		write(filepath.Join(staging, "ephemeral", "images", "req", "localai-output-1.tmp"), 1, 8*time.Hour)
		write(filepath.Join(staging, "models", "localai-output-2.tmp"), 1, 8*time.Hour)

		items, err := collectors.NewStaging([]string{staging, cacheTmp}).Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		got := byID(items)
		Expect(got).To(HaveLen(2))
		o := got[filepath.Join(staging, "localai-output-123.tmp")]
		Expect(o.Size).To(Equal(int64(100)))
		Expect(o.Protected).To(BeFalse())
		Expect(o.LastUsed).To(BeTemporally("~", time.Now().Add(-8*time.Hour), time.Second))
		Expect(got[filepath.Join(cacheTmp, "localai-staging-9.tmp")].Size).To(Equal(int64(50)))
	})

	It("protects recent files and files the worker has in use", func() {
		busy := filepath.Join(staging, "localai-output-busy.tmp")
		write(filepath.Join(staging, "localai-output-new.tmp"), 1, time.Minute)
		write(filepath.Join(staging, "localai-output-old.tmp"), 1, 7*time.Hour)
		write(busy, 1, 7*time.Hour)
		c := collectors.NewStaging([]string{staging}, collectors.WithInUse(func(p string) bool { return p == busy }))

		got := byID(mustItems(c.Items(ctx)))
		Expect(got[filepath.Join(staging, "localai-output-new.tmp")].Protected).To(BeTrue())
		Expect(got[filepath.Join(staging, "localai-output-old.tmp")].Protected).To(BeFalse())
		Expect(got[busy].Protected).To(BeTrue())
		Expect(got[filepath.Join(staging, "localai-output-new.tmp")].ProtectedReason).To(Equal(workerctl.ProtectedRecent))
		Expect(got[filepath.Join(staging, "localai-output-old.tmp")].ProtectedReason).To(BeEmpty())
		Expect(got[busy].ProtectedReason).To(Equal(workerctl.ProtectedInUse))
	})

	It("deletes an output file and tolerates a missing one", func() {
		p := filepath.Join(staging, "localai-output-1.tmp")
		write(p, 10, 7*time.Hour)
		c := collectors.NewStaging([]string{staging})
		item := mustItems(c.Items(ctx))[0]

		Expect(c.Delete(ctx, item)).To(Succeed())
		Expect(p).ToNot(BeAnExistingFile())
		Expect(c.Delete(ctx, item)).To(Succeed())
	})

	It("refuses files that do not match the rule or lie outside", func() {
		model := filepath.Join(staging, "model.gguf")
		write(model, 1, 90*time.Hour)
		nested := filepath.Join(staging, "ephemeral", "localai-output-1.tmp")
		write(nested, 1, 8*time.Hour)
		outside := filepath.Join(GinkgoT().TempDir(), "localai-output-1.tmp")
		write(outside, 1, 8*time.Hour)
		c := collectors.NewStaging([]string{staging})

		for _, p := range []string{model, nested, outside,
			filepath.Join(staging, "..", "localai-output-1.tmp"),
			filepath.Join(staging, "localai-output-..tmp")} {
			Expect(c.Delete(ctx, reclaim.Item{ID: p})).ToNot(Succeed(), p)
		}
		Expect(model).To(BeAnExistingFile())
		Expect(nested).To(BeAnExistingFile())
		Expect(outside).To(BeAnExistingFile())
	})

	It("refuses an output-named symlink that points outside", func() {
		outside := filepath.Join(GinkgoT().TempDir(), "victim")
		write(outside, 1, time.Hour)
		link := filepath.Join(staging, "localai-output-link.tmp")
		Expect(os.Symlink(outside, link)).To(Succeed())
		c := collectors.NewStaging([]string{staging})

		Expect(mustItems(c.Items(ctx))).To(BeEmpty())
		Expect(c.Delete(ctx, reclaim.Item{ID: link})).ToNot(Succeed())
		Expect(outside).To(BeAnExistingFile())
	})
})

func mustItems(items []reclaim.Item, err error) []reclaim.Item {
	GinkgoHelper()
	Expect(err).ToNot(HaveOccurred())
	return items
}
