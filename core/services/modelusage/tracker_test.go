package modelusage_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/modelusage"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("FileTracker", func() {
	var (
		dir   string
		clock time.Time
		now   func() time.Time
	)

	newTracker := func() *modelusage.FileTracker {
		return modelusage.NewFileTracker(dir, modelusage.WithClock(now))
	}
	usageFile := func() string { return filepath.Join(dir, modelusage.FileName) }
	tick := func(d time.Duration) { clock = clock.Add(d) }

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		clock = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		now = func() time.Time { return clock }
	})

	It("is a Tracker", func() {
		var _ modelusage.Tracker = newTracker()
	})

	It("returns the time of the last Touch", func() {
		t := newTracker()
		t.Touch("a")
		first := clock
		tick(time.Hour)
		t.Touch("a")
		Expect(t.LastUsed("a")).To(Equal(clock))
		Expect(t.LastUsed("a")).ToNot(Equal(first))
	})

	It("ignores an empty name", func() {
		t := newTracker()
		t.Touch("")
		Expect(t.Flush()).To(Succeed())
		Expect(usageFile()).ToNot(BeAnExistingFile())
	})

	Context("without a record", func() {
		It("falls back to the mtime of the YAML file", func() {
			yaml := filepath.Join(dir, "m.yaml")
			Expect(os.WriteFile(yaml, []byte("name: m\n"), 0o644)).To(Succeed())
			mt := time.Date(2025, 5, 6, 7, 8, 9, 0, time.UTC)
			Expect(os.Chtimes(yaml, mt, mt)).To(Succeed())
			Expect(newTracker().LastUsed("m")).To(BeTemporally("==", mt))
		})

		It("falls back to the mtime of the weights file when there is no YAML", func() {
			w := filepath.Join(dir, "weights.gguf")
			Expect(os.WriteFile(w, []byte("x"), 0o644)).To(Succeed())
			mt := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
			Expect(os.Chtimes(w, mt, mt)).To(Succeed())
			Expect(newTracker().LastUsed("weights.gguf")).To(BeTemporally("==", mt))
		})

		It("prefers the YAML over the weights file", func() {
			yaml := filepath.Join(dir, "m.yaml")
			Expect(os.WriteFile(yaml, []byte("x"), 0o644)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, "m"), []byte("x"), 0o644)).To(Succeed())
			mt := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
			Expect(os.Chtimes(yaml, mt, mt)).To(Succeed())
			Expect(newTracker().LastUsed("m")).To(BeTemporally("==", mt))
		})

		It("returns the zero time for an unknown model", func() {
			Expect(newTracker().LastUsed("nope").IsZero()).To(BeTrue())
		})

		It("does not look outside the models directory", func() {
			outside := filepath.Join(filepath.Dir(dir), filepath.Base(dir)+"-outside")
			Expect(os.WriteFile(outside, []byte("x"), 0o644)).To(Succeed())
			DeferCleanup(os.Remove, outside)
			Expect(newTracker().LastUsed("../" + filepath.Base(outside)).IsZero()).To(BeTrue())
		})

		It("prefers a record over the install time", func() {
			yaml := filepath.Join(dir, "m.yaml")
			Expect(os.WriteFile(yaml, []byte("x"), 0o644)).To(Succeed())
			t := newTracker()
			t.Touch("m")
			Expect(t.LastUsed("m")).To(Equal(clock))
		})
	})

	Context("persistence", func() {
		It("survives a flush and a reload", func() {
			t := newTracker()
			t.Touch("a")
			tick(time.Minute)
			t.Touch("b")
			Expect(t.Flush()).To(Succeed())

			again := newTracker()
			Expect(again.LastUsed("a")).To(BeTemporally("==", clock.Add(-time.Minute)))
			Expect(again.LastUsed("b")).To(BeTemporally("==", clock))
		})

		It("writes nothing when nothing changed", func() {
			t := newTracker()
			Expect(t.Flush()).To(Succeed())
			Expect(usageFile()).ToNot(BeAnExistingFile())
		})

		It("flushes on Close", func() {
			t := newTracker()
			t.Touch("a")
			Expect(t.Close()).To(Succeed())
			Expect(newTracker().LastUsed("a")).To(Equal(clock))
		})

		It("flushes in the background", func() {
			t := modelusage.NewFileTracker(dir, modelusage.WithClock(now), modelusage.WithFlushInterval(10*time.Millisecond))
			t.Start(GinkgoT().Context())
			DeferCleanup(t.Close)
			t.Touch("a")
			Eventually(usageFile).Should(BeAnExistingFile())
		})

		It("starts empty and logs when the file is corrupt", func() {
			Expect(os.WriteFile(usageFile(), []byte("{not json"), 0o644)).To(Succeed())
			t := newTracker()
			Expect(t.LastUsed("a").IsZero()).To(BeTrue())
			t.Touch("a")
			Expect(t.Flush()).To(Succeed())
			Expect(newTracker().LastUsed("a")).To(Equal(clock))
		})

		It("starts empty when the file is a directory", func() {
			Expect(os.Mkdir(usageFile(), 0o755)).To(Succeed())
			Expect(newTracker().LastUsed("a").IsZero()).To(BeTrue())
		})

		It("keeps the entries another process wrote to a shared directory", func() {
			a := newTracker()
			b := newTracker()
			a.Touch("from-a")
			Expect(a.Flush()).To(Succeed())
			tick(time.Second)
			b.Touch("from-b")
			Expect(b.Flush()).To(Succeed())

			fresh := newTracker()
			Expect(fresh.LastUsed("from-a").IsZero()).To(BeFalse())
			Expect(fresh.LastUsed("from-b").IsZero()).To(BeFalse())
			// and b learns about a's entry
			Expect(b.LastUsed("from-a").IsZero()).To(BeFalse())
		})
	})

	Context("atomic write", func() {
		It("leaves no temporary file and replaces the file in place", func() {
			t := newTracker()
			t.Touch("a")
			Expect(t.Flush()).To(Succeed())
			t.Touch("b")
			Expect(t.Flush()).To(Succeed())

			entries, err := os.ReadDir(dir)
			Expect(err).ToNot(HaveOccurred())
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			Expect(names).To(ConsistOf(modelusage.FileName))
		})

		It("keeps the old file and removes the temporary file when the write fails", func() {
			t := newTracker()
			t.Touch("a")
			Expect(t.Flush()).To(Succeed())
			before, err := os.ReadFile(usageFile())
			Expect(err).ToNot(HaveOccurred())

			// A directory in place of the target makes the rename fail.
			Expect(os.Remove(usageFile())).To(Succeed())
			Expect(os.MkdirAll(filepath.Join(usageFile(), "sub"), 0o755)).To(Succeed())
			t.Touch("b")
			Expect(t.Flush()).ToNot(Succeed())

			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				Expect(strings.Contains(e.Name(), ".tmp-")).To(BeFalse(), e.Name())
			}

			// Once the obstacle is gone the pending change is written.
			Expect(os.RemoveAll(usageFile())).To(Succeed())
			Expect(t.Flush()).To(Succeed())
			after, err := os.ReadFile(usageFile())
			Expect(err).ToNot(HaveOccurred())
			Expect(string(after)).To(ContainSubstring(`"b"`))
			Expect(string(before)).ToNot(ContainSubstring(`"b"`))
		})
	})

	Context("Forget", func() {
		It("drops the record and falls back to the install time", func() {
			yaml := filepath.Join(dir, "m.yaml")
			Expect(os.WriteFile(yaml, []byte("x"), 0o644)).To(Succeed())
			mt := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
			Expect(os.Chtimes(yaml, mt, mt)).To(Succeed())

			t := newTracker()
			t.Touch("m")
			t.Forget("m")
			Expect(t.LastUsed("m")).To(BeTemporally("==", mt))
		})

		It("removes the entry from the file", func() {
			t := newTracker()
			t.Touch("a")
			t.Touch("b")
			Expect(t.Flush()).To(Succeed())
			t.Forget("a")
			Expect(t.Flush()).To(Succeed())

			again := newTracker()
			Expect(again.LastUsed("a").IsZero()).To(BeTrue())
			Expect(again.LastUsed("b")).To(Equal(clock))
		})

		It("is undone by a later Touch", func() {
			t := newTracker()
			t.Touch("a")
			Expect(t.Flush()).To(Succeed())
			t.Forget("a")
			tick(time.Minute)
			t.Touch("a")
			Expect(t.Flush()).To(Succeed())
			Expect(newTracker().LastUsed("a")).To(Equal(clock))
		})
	})

	It("is safe for concurrent use", func() {
		t := modelusage.NewFileTracker(dir, modelusage.WithFlushInterval(time.Millisecond))
		t.Start(GinkgoT().Context())
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				defer GinkgoRecover()
				for i := 0; i < 200; i++ {
					name := fmt.Sprintf("m%d", i%10)
					t.Touch(name)
					_ = t.LastUsed(name)
					if i%50 == 0 {
						t.Forget(name)
						Expect(t.Flush()).To(Succeed())
					}
				}
			}(g)
		}
		wg.Wait()
		Expect(t.Close()).To(Succeed())
		Expect(t.Close()).To(Succeed())
	})

	It("is ignored by the model scan", func() {
		t := newTracker()
		t.Touch("a")
		Expect(t.Flush()).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "real-model"), []byte("x"), 0o644)).To(Succeed())

		ss, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		files, err := model.NewModelLoader(ss).ListFilesInModelPath()
		Expect(err).ToNot(HaveOccurred())
		Expect(files).To(ConsistOf("real-model"))
	})
})
