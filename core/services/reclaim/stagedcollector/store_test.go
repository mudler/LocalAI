// SPDX-License-Identifier: MIT
package stagedcollector_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/reclaim/stagedcollector"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// frontend answers the queries of a store the way a frontend would.
type frontend struct {
	mu      sync.Mutex
	shared  bool
	older   bool
	down    bool
	pinned  map[string]bool
	active  map[string]bool
	missing map[string]bool // "model/file" the frontend does not have
	idle    map[string]time.Duration
	probes  []string
	// sees is a directory of the frontend: a probe file in it means shared.
	sees string
	// during runs while a query is on its way, outside the lock.
	during func(workerctl.StagedModelsQuery)
}

func (f *frontend) query(_ context.Context, q workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
	if f.during != nil {
		f.during(q)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errors.New("frontend unreachable")
	}
	f.probes = append(f.probes, q.Probe...)
	a := &workerctl.StagedModelsAnswer{SharedModels: f.shared, OlderWorkers: f.older, Models: map[string]workerctl.StagedModelStatus{}}
	if f.sees != "" {
		for _, name := range q.Probe {
			if _, err := os.Stat(filepath.Join(f.sees, name)); err == nil {
				a.SharedModels = true
			}
		}
	}
	for _, m := range q.Models {
		st := workerctl.StagedModelStatus{Pinned: f.pinned[m.Model], Active: f.active[m.Model]}
		for _, file := range m.Files {
			if !f.missing[m.Model+"/"+file] {
				st.Restageable = append(st.Restageable, file)
			}
		}
		if d, ok := f.idle[m.Model]; ok {
			s := int64(d / time.Second)
			st.IdleSeconds = &s
		}
		a.Models[m.Model] = st
	}
	return a, nil
}

var _ = Describe("Staged models of a worker", func() {
	var (
		base, models, cache, state string
		fe                         *frontend
		clockMu                    sync.Mutex
		now                        time.Time
		busy                       map[string]bool
		busyMu                     sync.Mutex
		free                       int64
		settings                   reclaim.Settings
		ctx                        context.Context
	)

	clock := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return now }
	advance := func(d time.Duration) { clockMu.Lock(); defer clockMu.Unlock(); now = now.Add(d) }
	setBusy := func(m string, v bool) { busyMu.Lock(); defer busyMu.Unlock(); busy[m] = v }

	open := func() *stagedcollector.Store {
		s, err := stagedcollector.New(stagedcollector.Options{
			ModelsRoot: models, CacheRoot: cache, StatePath: state, NodeID: "node-a",
			Query: fe.query,
			Busy: func(m string) bool {
				busyMu.Lock()
				defer busyMu.Unlock()
				return busy[m]
			},
			Settings:  settings,
			Now:       clock,
			DiskUsage: func(string) (int64, int64, error) { return free, 1 << 30, nil },
		})
		Expect(err).ToNot(HaveOccurred())
		return s
	}

	// stage receives one file of a model the way the file server does.
	stage := func(s *stagedcollector.Store, model, name string, size int) string {
		GinkgoHelper()
		path := filepath.Join(models, model, name)
		done, err := s.Receive(ctx, model, path, int64(size), 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
		Expect(os.WriteFile(path, make([]byte, size), 0o640)).To(Succeed())
		Expect(os.WriteFile(path+".sha256", []byte("x"), 0o640)).To(Succeed())
		done(true)
		return path
	}

	run := func(s *stagedcollector.Store) []string {
		GinkgoHelper()
		res, err := s.Enforcer().Reclaim(ctx, reclaim.CategoryModels, 0)
		var limit *reclaim.StorageLimitError
		if !errors.As(err, &limit) {
			Expect(err).ToNot(HaveOccurred())
		}
		var out []string
		for _, ev := range res.Deleted {
			out = append(out, ev.Item.ID)
		}
		return out
	}

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		base, err = filepath.EvalSymlinks(GinkgoT().TempDir())
		Expect(err).ToNot(HaveOccurred())
		models = filepath.Join(base, "models")
		cache = filepath.Join(base, "cache")
		state = filepath.Join(base, "data", "staged-models.json")
		Expect(os.MkdirAll(models, 0o750)).To(Succeed())
		fe = &frontend{pinned: map[string]bool{}, active: map[string]bool{}, missing: map[string]bool{}, idle: map[string]time.Duration{}}
		now = time.Now()
		busy = map[string]bool{}
		free = 1 << 29
		settings = reclaim.Settings{Enabled: true, MaxSize: "250", MinFree: "0"}
	})

	Describe("review findings", func() {
		marker := func(id string) string { return filepath.Join(models, ".localai-worker-"+id+".keep") }

		It("judges the age of another marker by the clock of the file system, not its own", func() {
			// The file server runs an hour behind this host.
			skew := -time.Hour
			s, err := stagedcollector.New(stagedcollector.Options{
				ModelsRoot: models, StatePath: state, NodeID: "node-a", Query: fe.query,
				Busy: func(string) bool { return false }, Settings: settings,
				Stamp: func(path string) (time.Time, error) {
					at := time.Now().Add(skew)
					if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
						return time.Time{}, err
					}
					return at, os.Chtimes(path, at, at)
				},
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(os.WriteFile(marker("node-b"), nil, 0o600)).To(Succeed())
			at := time.Now().Add(skew - time.Minute)
			Expect(os.Chtimes(marker("node-b"), at, at)).To(Succeed())
			Expect(s.Shared(ctx)).To(BeTrue())
		})

		It("writes a marker that needs no space on a full disk, and refreshes its time", func() {
			s := open()
			s.Announce()
			old := time.Now().Add(-time.Hour)
			Expect(os.Chtimes(marker("node-a"), old, old)).To(Succeed())
			s.Announce()
			info, err := os.Stat(marker("node-a"))
			Expect(err).ToNot(HaveOccurred())
			Expect(info.Size()).To(BeZero())
			Expect(info.ModTime()).To(BeTemporally("~", time.Now(), time.Minute))
		})

		It("deletes nothing while an older worker could share the directory", func() {
			settings.MaxSize = "100000"
			a := stage(open(), "a", "w.bin", 100)
			advance(time.Hour)
			fe.older = true
			settings.MaxSize = "10"
			Expect(run(open())).To(BeEmpty())
			Expect(a).To(BeAnExistingFile())
		})

		It("does not take a probe file it could not write as proof of an own directory", func() {
			settings.MaxSize = "100000"
			a := stage(open(), "a", "w.bin", 100)
			advance(time.Hour)
			settings.MaxSize = "10"
			s := open()
			s.Announce()
			Expect(os.Chmod(models, 0o500)).To(Succeed())
			DeferCleanup(func() { _ = os.Chmod(models, 0o750) })
			Expect(s.Shared(ctx)).To(BeTrue())
			Expect(run(s)).To(BeEmpty())
			Expect(a).To(BeAnExistingFile())
		})

		It("evicts nothing for a model whose files together can never fit", func() {
			settings.MaxSize = "350"
			s := open()
			a := stage(s, "a", "w.bin", 200)
			advance(time.Hour)
			// 400 bytes in two files; the first alone would fit after an eviction.
			_, err := s.Receive(ctx, "big", filepath.Join(models, "big", "1.bin"), 200, 400)
			Expect(err).To(MatchError(ContainSubstring(workerctl.StagedStorageLimitText)))
			Expect(a).To(BeAnExistingFile())
		})

		It("makes room for the whole model before its first file", func() {
			settings.MaxSize = "450"
			s := open()
			a := stage(s, "a", "w.bin", 100)
			advance(time.Minute)
			b := stage(s, "b", "w.bin", 100)
			advance(time.Hour)
			done, err := s.Receive(ctx, "big", filepath.Join(models, "big", "1.bin"), 200, 400)
			Expect(err).ToNot(HaveOccurred())
			done(true)
			Expect(a).ToNot(BeAnExistingFile())
			Expect(b).ToNot(BeAnExistingFile())
		})

		It("keeps a file that a nested model name uses without having received it", func() {
			settings.MaxSize = "100000"
			s := open()
			both := stage(s, "org", filepath.Join("name", "w.bin"), 100)
			// The frontend asks about it for "org/name" and sends nothing.
			s.Touch("org/name", both)
			advance(time.Hour)
			settings.MaxSize = "10"
			run(open())
			Expect(both).To(BeAnExistingFile())
		})

		It("does not refuse what worked before on a disk full of unrecorded copies", func() {
			// The default floor is the low watermark, 10 GiB on a disk this small, and
			// less than that is free.
			settings = reclaim.Settings{Enabled: true}
			free = 50 << 20
			s := open()
			stage(s, "a", "w.bin", 100)
		})

		It("makes the file fit when the default floor cannot be kept", func() {
			settings = reclaim.Settings{Enabled: true}
			free = 500
			s := open()
			a := stage(s, "a", "w.bin", 400)
			advance(time.Hour)
			free = 100
			done, err := s.Receive(ctx, "b", filepath.Join(models, "b", "w.bin"), 300, 0)
			Expect(err).ToNot(HaveOccurred())
			done(false)
			Expect(a).ToNot(BeAnExistingFile())
		})
	})

	Describe("the order of eviction", func() {
		BeforeEach(func() { settings.MaxSize = "100000" })

		It("deletes the least recently used model first, by inference use and not by file time", func() {
			s := open()
			old := stage(s, "old", "w.bin", 100)
			advance(time.Hour)
			middle := stage(s, "middle", "w.bin", 100)
			advance(time.Hour)
			newest := stage(s, "newest", "w.bin", 100)
			advance(time.Hour)
			// "old" served a request a minute ago.
			fe.idle["old"] = time.Minute
			Expect(s.Refresh(ctx)).To(Succeed())
			delete(fe.idle, "old")
			settings.MaxSize = "250"

			Expect(run(open())).To(Equal([]string{"middle"}))
			Expect(middle).ToNot(BeAnExistingFile())
			Expect(middle + ".sha256").ToNot(BeAnExistingFile())
			Expect(filepath.Dir(middle)).ToNot(BeADirectory())
			Expect(old).To(BeAnExistingFile())
			Expect(newest).To(BeAnExistingFile())
		})

		It("keeps the last use over a restart of the worker", func() {
			s := open()
			a := stage(s, "a", "w.bin", 100)
			advance(time.Hour)
			b := stage(s, "b", "w.bin", 100)
			advance(time.Hour)
			fe.idle["a"] = 0
			Expect(s.Refresh(ctx)).To(Succeed())
			delete(fe.idle, "a")
			advance(time.Hour)
			settings.MaxSize = "150"

			Expect(run(open())).To(Equal([]string{"b"}))
			Expect(a).To(BeAnExistingFile())
			Expect(b).ToNot(BeAnExistingFile())
		})

		It("applies the time to live to the last use", func() {
			settings = reclaim.Settings{Enabled: true, MinFree: "0", TTL: "2h"}
			s := open()
			a := stage(s, "a", "w.bin", 10)
			b := stage(s, "b", "w.bin", 10)
			advance(3 * time.Hour)
			fe.idle["b"] = time.Minute
			Expect(run(s)).To(Equal([]string{"a"}))
			Expect(a).ToNot(BeAnExistingFile())
			Expect(b).To(BeAnExistingFile())
		})
	})

	Describe("protections", func() {
		var s *stagedcollector.Store
		var a, b string

		BeforeEach(func() {
			settings.MaxSize = "100000"
			s = open()
			a = stage(s, "a", "w.bin", 100)
			advance(time.Minute)
			b = stage(s, "b", "w.bin", 100)
			advance(time.Hour)
			settings.MaxSize = "150"
			s = open()
		})

		DescribeTable("takes the next model when the oldest one is in use", func(protect func()) {
			protect()
			Expect(run(s)).To(Equal([]string{"b"}))
			Expect(a).To(BeAnExistingFile())
			Expect(b).ToNot(BeAnExistingFile())
		},
			Entry("it has a backend process (loaded, loading or serving)", func() { setBusy("a", true) }),
			Entry("it is pinned", func() { fe.pinned["a"] = true }),
			Entry("it has a replica in the registry", func() { fe.active["a"] = true }),
			Entry("the frontend cannot send its file again", func() { fe.missing["a/w.bin"] = true }),
			Entry("the frontend asks about its files", func() { s.Touch("a", a) }),
		)

		It("keeps a model that is being transferred", func() {
			done, err := s.Receive(ctx, "a", filepath.Join(models, "a", "second.bin"), 0, 0)
			Expect(err).ToNot(HaveOccurred())
			advance(time.Hour)
			Expect(run(s)).To(Equal([]string{"b"}))
			done(false)
			Expect(a).To(BeAnExistingFile())
		})

		It("leaves a file the frontend does not have", func() {
			settings.MaxSize = "100000"
			s = open()
			extra := stage(s, "a", "gone.bin", 100)
			advance(time.Hour)
			fe.missing["a/gone.bin"] = true
			settings.MaxSize = "10"
			s = open()
			run(s)
			Expect(extra).To(BeAnExistingFile())
		})

		DescribeTable("says in the dry run why a staged model is kept", func(want string, protect func()) {
			protect()
			view, err := reclaim.Run(ctx, s.Enforcer(), reclaim.CategoryModels, true)
			Expect(err).ToNot(HaveOccurred())
			reasons := map[string]string{}
			for _, it := range view.Protected {
				reasons[it.ID] = it.ProtectedReason
			}
			Expect(reasons).To(HaveKeyWithValue("a", want))
		},
			Entry("in use", workerctl.ProtectedInUse, func() { setBusy("a", true) }),
			Entry("pinned", workerctl.ProtectedPinned, func() { fe.pinned["a"] = true }),
			Entry("a replica", workerctl.ProtectedReplica, func() { fe.active["a"] = true }),
			Entry("just asked about", workerctl.ProtectedRecent, func() { s.Touch("a", a) }),
			Entry("a shared directory", workerctl.ProtectedBlocked, func() { fe.shared = true }),
			// Without an answer nothing is known about the frontend's files.
			Entry("a frontend that does not answer", workerctl.ProtectedBlocked, func() { fe.down = true }),
		)

		It("deletes nothing when the frontend does not answer", func() {
			fe.down = true
			Expect(run(s)).To(BeEmpty())
			Expect(a).To(BeAnExistingFile())
			Expect(b).To(BeAnExistingFile())
		})

		It("leaves what the worker or a backend created by itself", func() {
			own := filepath.Join(models, "a", "converted.bin")
			Expect(os.WriteFile(own, make([]byte, 500), 0o640)).To(Succeed())
			boot := filepath.Join(models, "prefetched.gguf")
			Expect(os.WriteFile(boot, make([]byte, 500), 0o640)).To(Succeed())
			probed := filepath.Join(models, "c", "w.bin")
			Expect(os.MkdirAll(filepath.Dir(probed), 0o750)).To(Succeed())
			Expect(os.WriteFile(probed, make([]byte, 500), 0o640)).To(Succeed())
			// The frontend asked about it and sent nothing.
			s.Touch("c", probed)
			advance(time.Hour)
			settings.MaxSize = "10"
			s = open()
			Expect(run(s)).To(ConsistOf("a", "b"))
			Expect(own).To(BeAnExistingFile())
			Expect(boot).To(BeAnExistingFile())
			Expect(probed).To(BeAnExistingFile())
		})

		It("keeps a file that two staged models use", func() {
			// The tracking keys "x" and "x/y" give one path.
			settings.MaxSize = "100000"
			s = open()
			both := stage(s, "x", filepath.Join("y", "w.bin"), 100)
			done, err := s.Receive(ctx, "x/y", both, 0, 0)
			Expect(err).ToNot(HaveOccurred())
			done(true)
			advance(time.Hour)
			settings.MaxSize = "10"
			s = open()
			run(s)
			Expect(both).To(BeAnExistingFile())
		})

		It("does not follow a directory link out of the models directory", func() {
			outside := filepath.Join(base, "elsewhere")
			Expect(os.MkdirAll(outside, 0o750)).To(Succeed())
			Expect(os.Symlink(outside, filepath.Join(models, "linked"))).To(Succeed())
			settings.MaxSize = "100000"
			s = open()
			target := stage(s, "linked", "w.bin", 100)
			advance(time.Hour)
			settings.MaxSize = "10"
			s = open()
			run(s)
			Expect(target).To(BeAnExistingFile())
		})

		It("skips a model that came into use after the plan", func() {
			items, err := s.Items(ctx)
			Expect(err).ToNot(HaveOccurred())
			i := slices.IndexFunc(items, func(it reclaim.Item) bool { return it.ID == "a" })
			Expect(items[i].Protected).To(BeFalse())
			setBusy("a", true)
			Expect(s.Delete(ctx, items[i])).To(MatchError(reclaim.ErrSkipped))
			setBusy("a", false)
			s.Touch("a", a)
			Expect(s.Delete(ctx, items[i])).To(MatchError(reclaim.ErrSkipped))
			Expect(a).To(BeAnExistingFile())
		})
	})

	Describe("a shared models directory", func() {
		BeforeEach(func() { settings.MaxSize = "100000" })
		tight := func() *stagedcollector.Store { settings.MaxSize = "10"; return open() }

		It("is refused when the frontend runs in shared-models mode", func() {
			s := open()
			a := stage(s, "a", "w.bin", 1)
			advance(time.Hour)
			fe.shared = true
			s = tight()
			Expect(s.Shared(ctx)).To(BeTrue())
			Expect(run(s)).To(BeEmpty())
			Expect(a).To(BeAnExistingFile())
		})

		It("is refused when the frontend sees the files the worker writes", func() {
			s := open()
			a := stage(s, "a", "w.bin", 100)
			advance(time.Hour)
			fe.sees = models
			Expect(s.Shared(ctx)).To(BeTrue())
			s = tight()
			Expect(run(s)).To(BeEmpty())
			Expect(a).To(BeAnExistingFile())
			left, err := filepath.Glob(filepath.Join(models, workerctl.SharedProbePrefix+"*"))
			Expect(err).ToNot(HaveOccurred())
			Expect(left).To(BeEmpty())
		})

		It("does not show its marker files as models of a frontend", func() {
			open().Announce()
			markers, err := filepath.Glob(filepath.Join(models, ".localai-*"))
			Expect(err).ToNot(HaveOccurred())
			Expect(markers).ToNot(BeEmpty())
			loader := model.NewModelLoader(&system.SystemState{Model: system.Model{ModelsPath: models}})
			Expect(loader.ListFilesInModelPath()).To(BeEmpty())
		})

		It("is refused when another worker writes in it", func() {
			s := open()
			a := stage(s, "a", "w.bin", 100)
			advance(time.Hour)
			s = tight()
			s.Announce()
			Expect(os.WriteFile(filepath.Join(models, ".localai-worker-node-b.keep"), nil, 0o600)).To(Succeed())
			Expect(s.Shared(ctx)).To(BeTrue())
			Expect(run(s)).To(BeEmpty())
			Expect(a).To(BeAnExistingFile())

			old := time.Now().Add(-time.Hour)
			Expect(os.Chtimes(filepath.Join(models, ".localai-worker-node-b.keep"), old, old)).To(Succeed())
			Expect(s.Shared(ctx)).To(BeFalse())
		})
	})

	Describe("an incoming transfer", func() {
		It("makes room for it before it starts", func() {
			settings.MaxSize = "350"
			s := open()
			a := stage(s, "a", "w.bin", 100)
			advance(time.Minute)
			b := stage(s, "b", "w.bin", 100)
			advance(time.Hour)
			stage(s, "c", "w.bin", 100)
			Expect(a).To(BeAnExistingFile())
			advance(time.Hour)
			stage(s, "d", "w.bin", 100)
			Expect(a).ToNot(BeAnExistingFile())
			Expect(b).To(BeAnExistingFile())
		})

		It("fails with a storage limit error when only protected files are left", func() {
			s := open()
			a := stage(s, "a", "w.bin", 100)
			advance(time.Hour)
			fe.pinned["a"] = true
			_, err := s.Receive(ctx, "c", filepath.Join(models, "c", "w.bin"), 200, 0)
			Expect(err).To(MatchError(ContainSubstring(workerctl.StagedStorageLimitText)))
			var limit *reclaim.StorageLimitError
			Expect(errors.As(err, &limit)).To(BeTrue())
			Expect(a).To(BeAnExistingFile())
		})

		It("counts the transfers that are still running", func() {
			s := open()
			done, err := s.Receive(ctx, "a", filepath.Join(models, "a", "w.bin"), 200, 0)
			Expect(err).ToNot(HaveOccurred())
			_, err = s.Receive(ctx, "b", filepath.Join(models, "b", "w.bin"), 200, 0)
			Expect(err).To(MatchError(ContainSubstring(workerctl.StagedStorageLimitText)))
			done(false)
			done2, err := s.Receive(ctx, "b", filepath.Join(models, "b", "w.bin"), 200, 0)
			Expect(err).ToNot(HaveOccurred())
			done2(false)
		})

		It("keeps the free space of the disk", func() {
			settings = reclaim.Settings{Enabled: true, MinFree: "1000"}
			free = 1500
			s := open()
			_, err := s.Receive(ctx, "a", filepath.Join(models, "a", "w.bin"), 600, 0)
			Expect(err).To(MatchError(ContainSubstring(workerctl.StagedStorageLimitText)))
		})

		It("is not limited when the category is off", func() {
			settings = reclaim.Settings{MaxSize: "10"}
			s := open()
			stage(s, "a", "w.bin", 100)
		})

		It("is not limited in a shared directory", func() {
			fe.shared = true
			settings.MaxSize = "10"
			s := open()
			stage(s, "a", "w.bin", 100)
		})
	})

	It("never deletes a file that a load running at the same time was told it has", func() {
		settings = reclaim.Settings{Enabled: true, MinFree: "0", MaxSize: "100000"}
		path := stage(open(), "a", "w.bin", 100)
		settings.MaxSize = "10"
		s := open()
		for range 100 {
			advance(time.Hour)
			var wg sync.WaitGroup
			var present bool
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, _ = s.Enforcer().Reclaim(ctx, reclaim.CategoryModels, 0)
			}()
			go func() {
				defer wg.Done()
				// A load asks for the file: touch, then look.
				s.Touch("a", path)
				_, err := os.Stat(path)
				present = err == nil
			}()
			wg.Wait()
			if present {
				Expect(path).To(BeAnExistingFile())
			} else {
				Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
				done, err := s.Receive(ctx, "a", path, 0, 0)
				Expect(err).ToNot(HaveOccurred())
				Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
				Expect(os.WriteFile(path, make([]byte, 100), 0o640)).To(Succeed())
				done(true)
			}
		}
	})

	It("stops a run when the limits change, also when something else lists meanwhile", func() {
		settings.MaxSize = "100000"
		s := open()
		a := stage(s, "a", "w.bin", 100)
		advance(time.Hour)
		b := stage(s, "b", "w.bin", 100)
		advance(time.Hour)
		tight := settings
		tight.MaxSize = "10"
		s.SetSettings(tight)

		deletes := 0
		fe.during = func(q workerctl.StagedModelsQuery) {
			// Only the check before a delete asks without a probe file.
			if len(q.Probe) != 0 {
				return
			}
			if deletes++; deletes == 2 {
				loose := tight
				loose.MaxSize = "100000"
				s.SetSettings(loose)
				_, err := s.Items(ctx) // a status call
				Expect(err).ToNot(HaveOccurred())
			}
		}
		Expect(run(s)).To(Equal([]string{"a"}))
		Expect(a).ToNot(BeAnExistingFile())
		Expect(b).To(BeAnExistingFile())
	})

	Describe("the record of a model with thousands of files", func() {
		const files = 3000
		BeforeEach(func() { settings.MaxSize = "1000000000" })

		It("is not rewritten for every file, and survives a crash", func() {
			s := open()
			var last os.FileInfo
			rewrites := 0
			seen := func() {
				if info, err := os.Stat(state); err == nil {
					if last == nil || !os.SameFile(last, info) {
						rewrites++
					}
					last = info
				}
			}
			dir := filepath.Join(models, "m")
			Expect(os.MkdirAll(dir, 0o750)).To(Succeed())
			start := time.Now()
			for i := range files {
				path := filepath.Join(dir, fmt.Sprintf("model-%05d-of-03000.safetensors", i))
				s.Touch("m", path) // the HEAD
				done, err := s.Receive(ctx, "m", path, 1, files)
				Expect(err).ToNot(HaveOccurred())
				Expect(os.WriteFile(path, []byte("x"), 0o600)).To(Succeed())
				done(true)
				seen()
			}
			GinkgoWriter.Printf("recording %d files took %s, %d rewrites of the record\n", files, time.Since(start), rewrites)
			Expect(rewrites).To(BeNumerically("<=", 5))

			// No stop and no further call: the process is gone.
			advance(time.Hour)
			settings.MaxSize = "10"
			crashed := open()
			items, err := crashed.Items(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(items).To(HaveLen(1))
			Expect(items[0].Size).To(BeNumerically("==", files))
		})

		It("keeps what was recorded around a line that a crash cut short", func() {
			s := open()
			stage(s, "a", "w.bin", 100)
			journal, err := os.OpenFile(state+".journal", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			Expect(err).ToNot(HaveOccurred())
			_, err = journal.WriteString("\n{\"m\":\"b")
			Expect(err).ToNot(HaveOccurred())
			Expect(journal.Close()).To(Succeed())
			stage(s, "c", "w.bin", 100)

			advance(time.Hour)
			items, err := open().Items(ctx)
			Expect(err).ToNot(HaveOccurred())
			var ids []string
			for _, it := range items {
				ids = append(ids, it.ID)
			}
			Expect(ids).To(ConsistOf("a", "c"))
		})
	})

	It("reports the bytes it could free", func() {
		s := open()
		stage(s, "a", "w.bin", 100)
		stage(s, "b", "w.bin", 50)
		advance(time.Hour)
		fe.pinned["b"] = true
		Expect(s.Refresh(ctx)).To(Succeed())
		Expect(s.Reclaimable()).To(BeNumerically("==", 101))
	})
})
