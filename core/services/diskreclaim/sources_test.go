package diskreclaim

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/services/reclaim"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

var epoch = time.Unix(2_000_000_000, 0)

func write(t *testing.T, path string, size int, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	mt := epoch.Add(-age)
	if err := os.Chtimes(path, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func ids(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

func TestStagingListsOnlyIdleItemsOfNamesLocalAIWrites(t *testing.T) {
	models, staging := t.TempDir(), t.TempDir()
	write(t, filepath.Join(staging, "localai-oci-old", "layer"), 100, 3*time.Hour)
	write(t, filepath.Join(staging, "localai-oci-live", "layer"), 100, time.Minute)
	write(t, filepath.Join(staging, "someone-elses-dir", "x"), 100, 30*24*time.Hour)
	write(t, filepath.Join(models, ".artifacts", ".partial", "tree-old", "blob"), 100, 5*time.Hour)
	write(t, filepath.Join(models, "m", "weights.gguf.partial"), 100, 2*time.Hour)
	write(t, filepath.Join(models, "m", "weights.gguf.partial2"), 100, 2*time.Hour)
	write(t, filepath.Join(models, "m", "live.gguf.partial"), 100, time.Minute)
	write(t, filepath.Join(models, "m", "weights.gguf"), 100, 90*24*time.Hour)

	s := &StagingSource{ModelsPath: models, StagingPath: staging, Now: func() time.Time { return epoch }}
	cs, err := s.Candidates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := ids(cs)
	want := map[string]bool{"localai-oci-old": true, filepath.Join(".artifacts", ".partial", "tree-old"): true, filepath.Join("m", "weights.gguf.partial"): true}
	if len(got) != len(want) {
		t.Fatalf("want %v, got %v", want, got)
	}
	for _, g := range got {
		if !want[g] {
			t.Fatalf("unexpected candidate %q in %v", g, got)
		}
	}
	for _, c := range cs {
		if c.Size != 100 {
			t.Fatalf("size of %s: %d", c.ID, c.Size)
		}
		if err := s.Delete(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(staging, "localai-oci-live", "layer"), filepath.Join(staging, "someone-elses-dir", "x"),
		filepath.Join(models, "m", "weights.gguf"), filepath.Join(models, "m", "live.gguf.partial"), filepath.Join(models, "m", "weights.gguf.partial2")} {
		if !exists(p) {
			t.Fatalf("%s must stay", p)
		}
	}
	if exists(filepath.Join(staging, "localai-oci-old")) {
		t.Fatal("the idle directory must go")
	}
}

func TestStagingSkipsAnItemTouchedSinceTheListing(t *testing.T) {
	staging := t.TempDir()
	p := filepath.Join(staging, "localai-oci-x", "layer")
	write(t, p, 10, 3*time.Hour)
	s := &StagingSource{StagingPath: staging, Now: func() time.Time { return epoch }}
	cs, _ := s.Candidates(context.Background())
	if len(cs) != 1 {
		t.Fatal("want one candidate")
	}
	write(t, p, 10, time.Second) // a download resumed
	if err := s.Delete(context.Background(), cs[0]); err != ErrSkipped {
		t.Fatalf("want ErrSkipped, got %v", err)
	}
	if !exists(p) {
		t.Fatal("the file must stay")
	}
}

func TestRemoveBelowRefusesPathsOutsideTheRootAndLinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	write(t, filepath.Join(outside, "keep"), 1, time.Hour)
	if err := removeBelow(root, outside); err == nil || !exists(filepath.Join(outside, "keep")) {
		t.Fatal("a path outside the root must be refused")
	}
	if err := removeBelow(root, root); err == nil {
		t.Fatal("the root itself must be refused")
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := removeBelow(root, filepath.Join(root, "link")); err == nil || !exists(filepath.Join(outside, "keep")) {
		t.Fatal("a link must be refused and its target kept")
	}
	if err := removeBelow(root, filepath.Join(root, "link", "keep")); err == nil || !exists(filepath.Join(outside, "keep")) {
		t.Fatal("a path that leaves the root through a link must be refused")
	}
}

func TestPromptCacheSourceOrdersExpiredBeforeLRU(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "llama-cpp", "0123456789abcdef-fedcba9876543210")
	name := func(h string) string {
		return "aaaaaaaaaaaaaaaa-0000000000000000-" + h + ".cache"
	}
	h := func(c byte) string { return string(repeat(c, 32)) }
	write(t, filepath.Join(dir, name(h('1'))), 10, 2*time.Hour)
	write(t, filepath.Join(dir, name(h('2'))), 10, 10*24*time.Hour)
	write(t, filepath.Join(dir, name(h('3'))), 10, time.Minute)
	write(t, filepath.Join(dir, name(h('4'))+".tmp"), 10, time.Minute) // a write in progress
	s := &PromptCacheSource{Store: pc.NewDiskStore(root), Policy: func() pc.Policy {
		return pc.Policy{TTL: 7 * 24 * time.Hour, Now: func() time.Time { return epoch }}
	}}
	cs, err := s.Candidates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 || cs[0].Reason != pc.EvictExpired || cs[1].Reason != pc.EvictLRU || cs[2].Reason != pc.EvictLRU {
		t.Fatalf("want expired, then LRU, never the write in progress: %+v", cs)
	}
	if !cs[1].LastUsed.Before(cs[2].LastUsed) {
		t.Fatal("least recently used first")
	}
	if err := s.Delete(context.Background(), cs[0]); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dir, name(h('2')))) || !exists(filepath.Join(dir, name(h('1')))) {
		t.Fatal("only the chosen entry goes")
	}
}

func repeat(c byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = c
	}
	return b
}

func TestBackendsListsOnlyIdlePreviousBuildsNextToALiveBuild(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"llama-cpp", "piper", "whisper", "kokoro"} {
		write(t, filepath.Join(dir, d, "run.sh"), 10, 90*24*time.Hour)
	}
	write(t, filepath.Join(dir, "llama-cpp.backup", "lib"), 1000, 48*time.Hour)      // loaded: protected
	write(t, filepath.Join(dir, "piper.backup", "lib"), 500, 48*time.Hour)           // goes
	write(t, filepath.Join(dir, "whisper.install-backup", "lib"), 300, 72*time.Hour) // goes
	write(t, filepath.Join(dir, "kokoro.backup", "lib"), 200, time.Hour)             // too recent
	write(t, filepath.Join(dir, "orphan.backup", "lib"), 200, 90*24*time.Hour)       // no live build: may be the only copy
	write(t, filepath.Join(dir, "piper.upgrade-tmp", "lib"), 200, 90*24*time.Hour)   // not this tier
	s := &BackendsSource{BackendsPath: dir, Now: func() time.Time { return epoch },
		InUse: func(b string) bool { return b == "llama-cpp" }}
	cs, err := s.Candidates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := ids(cs)
	if len(got) != 2 || got[0] != "whisper.install-backup" || got[1] != "piper.backup" {
		t.Fatalf("oldest first, only what is safe: %v", got)
	}
	if cs[1].Size != 500 {
		t.Fatalf("size %d", cs[1].Size)
	}
	for _, c := range cs {
		if err := s.Delete(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	for _, keep := range []string{"llama-cpp", "llama-cpp.backup", "piper", "kokoro.backup", "orphan.backup", "piper.upgrade-tmp", "whisper"} {
		if !exists(filepath.Join(dir, keep)) {
			t.Fatalf("%s must stay", keep)
		}
	}
	// The backend became busy after the listing.
	s.InUse = func(string) bool { return true }
	write(t, filepath.Join(dir, "piper.backup", "lib"), 1, 48*time.Hour)
	if err := s.Delete(context.Background(), cs[1]); err != ErrSkipped {
		t.Fatalf("want ErrSkipped, got %v", err)
	}
}

type fakeCollector struct {
	items   []reclaim.Item
	deleted []string
	skip    string
}

func (f *fakeCollector) Category() reclaim.Category                    { return reclaim.CategoryModels }
func (f *fakeCollector) DiskPath() string                              { return "" }
func (f *fakeCollector) Items(context.Context) ([]reclaim.Item, error) { return f.items, nil }
func (f *fakeCollector) Delete(_ context.Context, it reclaim.Item) error {
	if it.ID == f.skip {
		return reclaim.ErrSkipped
	}
	f.deleted = append(f.deleted, it.ID)
	return nil
}

func TestStagedModelsNeverListsProtectedModelsAndOrdersByLastUse(t *testing.T) {
	c := &fakeCollector{items: []reclaim.Item{
		{ID: "newer", Size: 10, LastUsed: epoch.Add(-time.Hour)},
		{ID: "loaded", Size: 10, LastUsed: epoch.Add(-100 * time.Hour), Protected: true, ProtectedReason: "in_use"},
		{ID: "pinned", Size: 10, LastUsed: epoch.Add(-200 * time.Hour), Protected: true},
		{ID: "older", Size: 10, LastUsed: epoch.Add(-50 * time.Hour)},
		{ID: "empty", Size: 0, LastUsed: epoch.Add(-300 * time.Hour)},
	}, skip: "newer"}
	s := &StagedModelsSource{Collector: c}
	cs, err := s.Candidates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(cs); len(got) != 2 || got[0] != "older" || got[1] != "newer" {
		t.Fatalf("got %v", got)
	}
	if err := s.Delete(context.Background(), cs[0]); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(context.Background(), cs[1]); err != ErrSkipped {
		t.Fatalf("a model that became busy must be skipped, got %v", err)
	}
	if len(c.deleted) != 1 || c.deleted[0] != "older" {
		t.Fatalf("deleted %v", c.deleted)
	}
}

func TestStagedModelsTierListsNothingWhileSwitchedOff(t *testing.T) {
	c := &fakeCollector{items: []reclaim.Item{{ID: "m", Size: 10, LastUsed: epoch}}}
	on := false
	s := &StagedModelsSource{Collector: c, Enabled: func() bool { return on }}
	if cs, _ := s.Candidates(context.Background()); len(cs) != 0 {
		t.Fatalf("switched off, got %v", ids(cs))
	}
	on = true
	if cs, _ := s.Candidates(context.Background()); len(cs) != 1 {
		t.Fatalf("switched on, got %v", ids(cs))
	}
}
