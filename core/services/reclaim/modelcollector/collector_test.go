package modelcollector_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/modelusage"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/reclaim/modelcollector"
	"github.com/mudler/LocalAI/pkg/system"
)

var _ = Describe("models collector", func() {
	var (
		dir     string
		state   *system.SystemState
		loader  *config.ModelConfigLoader
		usage   *modelusage.FileTracker
		loaded  []string
		busy    map[string]bool
		deleted []string
		col     *modelcollector.Collector
		ctx     = context.Background()
		base    = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	)

	install := func(name string, weights, mmproj int, extra string) {
		yaml := "name: " + name + "\nbackend: llama-cpp\nparameters:\n  model: " + name + "/w.gguf\n" + extra
		if mmproj > 0 {
			yaml += "mmproj: " + name + "/p.gguf\n"
		}
		Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(yaml), 0o644)).To(Succeed())
		Expect(os.MkdirAll(filepath.Join(dir, name), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, name, "w.gguf"), make([]byte, weights), 0o644)).To(Succeed())
		if mmproj > 0 {
			Expect(os.WriteFile(filepath.Join(dir, name, "p.gguf"), make([]byte, mmproj), 0o644)).To(Succeed())
		}
	}
	reload := func() {
		loader = config.NewModelConfigLoader(dir)
		Expect(loader.LoadModelConfigsFromPath(dir)).To(Succeed())
		col = modelcollector.New(modelcollector.Options{
			SystemState: state, Configs: loader, Usage: usage,
			Loaded: func() []string { return loaded },
			Busy:   func(n string) bool { return busy[n] },
			Delete: func(_ context.Context, n string) error {
				deleted = append(deleted, n)
				return gallery.DeleteModelFromSystem(state, n)
			},
			Now: func() time.Time { return base },
		})
	}
	byID := func(items []reclaim.Item) map[string]reclaim.Item {
		m := map[string]reclaim.Item{}
		for _, it := range items {
			m[it.ID] = it
		}
		return m
	}

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		var err error
		state, err = system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		usage = modelusage.NewFileTracker(dir, modelusage.WithClock(func() time.Time { return base }))
		loaded, busy, deleted = nil, map[string]bool{}, nil
	})

	It("is the models category on the models directory", func() {
		reload()
		Expect(col.Category()).To(Equal(reclaim.CategoryModels))
		Expect(col.DiskPath()).To(Equal(dir))
	})

	It("sizes a model as weights plus projector", func() {
		install("a", 1000, 200, "")
		reload()
		items, err := col.Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(items).To(HaveLen(1))
		Expect(items[0].ID).To(Equal("a"))
		Expect(items[0].Size).To(Equal(int64(1200)))
	})

	It("protects loaded, busy and pinned models", func() {
		install("loaded", 10, 0, "")
		install("busy", 10, 0, "")
		install("pinned", 10, 0, "pinned: true\n")
		install("free", 10, 0, "")
		loaded = []string{"loaded"}
		busy["busy"] = true
		reload()

		items, err := col.Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		m := byID(items)
		Expect(m["loaded"].Protected).To(BeTrue())
		Expect(m["busy"].Protected).To(BeTrue())
		Expect(m["pinned"].Protected).To(BeTrue())
		Expect(m["free"].Protected).To(BeFalse())
	})

	It("protects a model that is pinned and disabled", func() {
		install("p", 10, 0, "pinned: true\ndisabled: true\n")
		reload()
		items, err := col.Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(byID(items)["p"].Protected).To(BeTrue())
		Expect(col.Delete(ctx, reclaim.Item{ID: "p"})).To(MatchError(reclaim.ErrSkipped))
		Expect(filepath.Join(dir, "p.yaml")).To(BeAnExistingFile())
	})

	Describe("a model that comes into use after the plan", func() {
		BeforeEach(func() {
			install("a", 600, 0, "")
			install("b", 600, 0, "")
			usage.Touch("a")
			reload()
		})

		It("is skipped when it was loaded since", func() {
			loaded = []string{"a"}
			err := col.Delete(ctx, reclaim.Item{ID: "a"})
			Expect(err).To(MatchError(reclaim.ErrSkipped))
			Expect(deleted).To(BeEmpty())
			Expect(filepath.Join(dir, "a", "w.gguf")).To(BeAnExistingFile())
		})

		It("is skipped when an operation started on it", func() {
			busy["a"] = true
			Expect(col.Delete(ctx, reclaim.Item{ID: "a"})).To(MatchError(reclaim.ErrSkipped))
			Expect(deleted).To(BeEmpty())
		})

		It("is reported as skipped, not as failed or freed, by the enforcer", func() {
			enf := reclaim.NewEnforcer(
				staticSource{reclaim.Settings{Enabled: true, MaxSize: "700", MinFree: "0"}},
				reclaim.WithDiskStat(func(string) (int64, int64, error) { return 1 << 30, 1 << 40, nil }))
			wrapped := &loadOnList{Collector: col, load: func() { loaded = []string{"a"} }}
			enf.Register(wrapped)
			res, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Skipped).To(HaveLen(1))
			Expect(res.Skipped[0].Item.ID).To(Equal("a"))
			Expect(res.Failed).To(BeEmpty())
			Expect(res.Deleted).To(BeEmpty())
			Expect(res.BytesFreed).To(BeZero())
			Expect(enf.Recent()).To(BeEmpty())
			Expect(filepath.Join(dir, "a.yaml")).To(BeAnExistingFile())
		})
	})

	It("protects a model whose configuration cannot be read", func() {
		install("a", 10, 0, "")
		install("b", 10, 0, "")
		reload()
		Expect(os.WriteFile(filepath.Join(dir, "a.yaml"), []byte("name: [unclosed\n"), 0o644)).To(Succeed())
		items, err := col.Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		m := byID(items)
		Expect(m["a"].Protected).To(BeTrue())
		Expect(m["b"].Protected).To(BeFalse())
	})

	It("reports a delete that left files behind as a failure that frees nothing", func() {
		install("a", 600, 0, "")
		install("b", 600, 0, "")
		usage.Touch("a")
		reload()
		col = modelcollector.New(modelcollector.Options{
			SystemState: state, Configs: loader, Usage: usage,
			Delete: func(_ context.Context, n string) error {
				return &gallery.IncompleteDeleteError{Model: n, Errs: []error{errors.New("remove /models/a/w.gguf: permission denied")}}
			},
			Now: func() time.Time { return base },
		})
		enf := reclaim.NewEnforcer(
			staticSource{reclaim.Settings{Enabled: true, MaxSize: "700", MinFree: "0"}},
			reclaim.WithDiskStat(func(string) (int64, int64, error) { return 1 << 30, 1 << 40, nil }))
		enf.Register(col)

		res, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
		Expect(err).To(HaveOccurred())
		var incomplete *gallery.IncompleteDeleteError
		Expect(errors.As(err, &incomplete)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("w.gguf"))
		Expect(res.Failed).To(HaveLen(1))
		Expect(res.Deleted).To(BeEmpty())
		Expect(res.BytesFreed).To(BeZero())
		Expect(enf.Recent()).To(BeEmpty())
	})

	It("counts a file that two models share once in the space used", func() {
		install("a", 100, 0, "")
		install("b", 100, 0, "")
		Expect(os.WriteFile(filepath.Join(dir, "shared.gguf"), make([]byte, 500), 0o644)).To(Succeed())
		for _, n := range []string{"a", "b"} {
			Expect(os.WriteFile(filepath.Join(dir, n+".yaml"),
				[]byte("name: "+n+"\nbackend: llama-cpp\nparameters:\n  model: "+n+"/w.gguf\nmmproj: shared.gguf\n"), 0o644)).To(Succeed())
		}
		reload()
		items, err := col.Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(byID(items)["a"].Size).To(Equal(int64(100)))
		enf := reclaim.NewEnforcer(
			staticSource{reclaim.Settings{Enabled: false, MinFree: "0"}},
			reclaim.WithDiskStat(func(string) (int64, int64, error) { return 1 << 30, 1 << 40, nil }))
		enf.Register(col)
		rep, err := enf.Plan(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(rep.Used).To(Equal(byID(items)["a"].Size + byID(items)["b"].Size + 500))
	})

	It("takes LastUsed from the tracker and orders by it", func() {
		install("a", 10, 0, "")
		install("b", 10, 0, "")
		install("c", 10, 0, "")
		usage.Touch("b") // base
		usage.Forget("a")
		reload()
		items, err := col.Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		m := byID(items)
		Expect(m["b"].LastUsed).To(Equal(base))
		for _, it := range items {
			Expect(it.LastUsed.IsZero()).To(BeFalse())
		}
		// a and c fall back to the install time, which is the YAML mtime.
		fi, err := os.Stat(filepath.Join(dir, "c.yaml"))
		Expect(err).ToNot(HaveOccurred())
		Expect(m["c"].LastUsed).To(Equal(fi.ModTime()))
	})

	It("counts a model with no usage record as used now", func() {
		install("a", 10, 0, "")
		reload()
		col = modelcollector.New(modelcollector.Options{
			SystemState: state, Configs: loader, Delete: func(context.Context, string) error { return nil },
			Now: func() time.Time { return base },
		})
		items, err := col.Items(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(items[0].LastUsed).To(Equal(base))
	})

	It("deletes the files and the configuration and forgets the usage", func() {
		install("a", 1000, 200, "")
		install("b", 10, 0, "")
		usage.Touch("a")
		reload()
		Expect(usage.LastUsed("a")).To(Equal(base))

		Expect(col.Delete(ctx, reclaim.Item{ID: "a"})).To(Succeed())

		Expect(deleted).To(Equal([]string{"a"}))
		Expect(filepath.Join(dir, "a.yaml")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(dir, "a", "w.gguf")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(dir, "a", "p.gguf")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(dir, "b.yaml")).To(BeAnExistingFile())
		Expect(filepath.Join(dir, "b", "w.gguf")).To(BeAnExistingFile())
		// Forgotten: the record is gone, the install time is gone too.
		Expect(usage.LastUsed("a").IsZero()).To(BeTrue())
	})

	It("does not error for a model that is already gone", func() {
		reload()
		Expect(col.Delete(ctx, reclaim.Item{ID: "ghost"})).To(Succeed())
		Expect(deleted).To(BeEmpty())
	})

	It("works with the enforcer: a protected model survives a plan", func() {
		install("old", 600, 0, "")
		install("loaded", 600, 0, "")
		loaded = []string{"loaded"}
		usage.Touch("old")
		reload()
		enf := reclaim.NewEnforcer(
			staticSource{reclaim.Settings{Enabled: true, MaxSize: "700", MinFree: "0"}},
			reclaim.WithDiskStat(func(string) (int64, int64, error) { return 1 << 30, 1 << 40, nil }))
		enf.Register(col)

		res, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Deleted).To(HaveLen(1))
		Expect(deleted).To(Equal([]string{"old"}))
		Expect(filepath.Join(dir, "loaded.yaml")).To(BeAnExistingFile())
	})
})

// loadOnList makes a model load right after the plan lists the items.
type loadOnList struct {
	*modelcollector.Collector
	load func()
}

func (l *loadOnList) Items(ctx context.Context) ([]reclaim.Item, error) {
	items, err := l.Collector.Items(ctx)
	l.load()
	return items, err
}

type staticSource struct{ s reclaim.Settings }

func (staticSource) Interval() time.Duration                      { return time.Minute }
func (s staticSource) Settings(reclaim.Category) reclaim.Settings { return s.s }
