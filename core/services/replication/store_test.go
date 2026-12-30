// SPDX-License-Identifier: MIT

package replication

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/recovery"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestReplication(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Replication")
}

func testTree(dir string) *Tree {
	return &Tree{Info: Dataset{ID: "test", Format: "files", Version: 1, Modes: []string{Off, Full, Inventory, Selected}, Default: Policy{Mode: Full, IntervalSeconds: 5, RetentionDays: 2}}, Roots: []Root{{Dir: dir, Prefix: "data", Databases: true, Documents: true}}}
}
func writeTest(file string, b []byte) {
	GinkgoHelper()
	Expect(os.MkdirAll(filepath.Dir(file), 0700)).To(Succeed())
	Expect(os.WriteFile(file, b, 0600)).To(Succeed())
}

func testDB(file string) *sql.DB {
	GinkgoHelper()
	// GORM registers a sqlite3 stub even when cgo is disabled. Exercise
	// the same pure-Go driver as the primary in both build configurations.
	db, err := sql.Open("sqlite", file)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(db.Close)
	_, err = db.Exec("PRAGMA journal_mode=WAL")
	Expect(err).NotTo(HaveOccurred())
	return db
}

var _ = Describe("Recovery points", func() {
	var s *Store
	var tree *Tree
	var src, dst string
	var policy Policy
	var now time.Time
	ctx := context.Background()
	BeforeEach(func() {
		src = GinkgoT().TempDir()
		dst = filepath.Join(GinkgoT().TempDir(), "restored")
		var err error
		s, err = OpenStore(filepath.Join(GinkgoT().TempDir(), "replica"), 1)
		Expect(err).NotTo(HaveOccurred())
		now = time.Now().UTC()
		s.now = func() time.Time { now = now.Add(time.Second); return now }
		tree = testTree(src)
		policy = tree.Info.Default
	})
	publish := func() Receipt {
		GinkgoHelper()
		p, _, err := Publish(ctx, s, tree, policy)
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Activate(ctx, RecoverySet{Protocol: Protocol, Points: map[string]string{p.Dataset: p.ID}})).To(Succeed())
		return p
	}

	It("pairs over loopback and transfers only missing chunks, even after losing a receipt", func() {
		secret := strings.Repeat("s", 48)
		server := httptest.NewServer(s.Handler(secret))
		defer server.Close()
		file := filepath.Join(GinkgoT().TempDir(), "key")
		writeTest(file, []byte(secret))
		peer, err := NewPeer(server.URL, file)
		Expect(err).NotTo(HaveOccurred())
		data := bytes.Repeat([]byte("x"), ChunkSize+6)
		name := filepath.Join(src, "model.gguf")
		writeTest(name, data)
		p, sent, err := Publish(ctx, peer, tree, policy)
		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(Equal(int64(len(data))))
		second, sent, err := Publish(ctx, peer, tree, policy)
		Expect(err).NotTo(HaveOccurred())
		Expect(second.ID).To(Equal(p.ID))
		Expect(sent).To(BeZero())
		data[ChunkSize]++
		writeTest(name, data)
		_, sent, err = Publish(ctx, peer, tree, policy)
		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(Equal(int64(6)))
		Expect(peer.History(ctx, "test")).To(HaveLen(2))
		set := RecoverySet{Protocol: Protocol, Points: map[string]string{p.Dataset: p.ID}}
		Expect(peer.Activate(ctx, set)).To(Succeed())
		Expect(s.Current(ctx)).To(Equal(set))
		Expect(peer.Verify(ctx, "test", p.ID)).To(HaveField("ID", p.ID))
		peer.token = strings.Repeat("a", 48)
		_, err = peer.History(ctx, "test")
		Expect(err).To(MatchError(ContainSubstring("401")))
		Expect(CheckURL("http://example.org")).To(HaveOccurred())
		Expect(CheckURL("https://a:b@example.org")).To(HaveOccurred())
		Expect(CheckURL("https://example.org")).To(Succeed())
	})

	It("captures a live WAL and refuses to publish a database with dangling or corrupt attachments", func() {
		db := testDB(filepath.Join(src, "a.db"))
		data := []byte("invoice")
		_, err := db.Exec("CREATE TABLE files(stored TEXT, sha256 TEXT)")
		Expect(err).NotTo(HaveOccurred())
		_, err = db.Exec("INSERT INTO files VALUES ('file', ?)", digest(data))
		Expect(err).NotTo(HaveOccurred())
		tree.Checks = []Check{{Database: "data/a.db", Table: "files", Column: "stored", Digest: "sha256", Directory: "data/files", Layout: "flat"}}
		_, _, err = Publish(ctx, s, tree, policy)
		Expect(err).To(MatchError(ContainSubstring("attachment")))
		Expect(s.History(ctx, "test")).To(BeEmpty())
		file := filepath.Join(src, "files/file")
		writeTest(file, []byte("wrong"))
		_, _, err = Publish(ctx, s, tree, policy)
		Expect(err).To(HaveOccurred())
		writeTest(file, data)
		p := publish()
		Expect(p.Files).To(Equal(2))
		Expect(s.Restore(ctx, dst, nil)).To(Succeed())
		copy, err := recovery.OpenSnapshot(filepath.Join(dst, "data/a.db"))
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = copy.Close() }()
		var count int
		Expect(copy.QueryRow("SELECT count(*) FROM files").Scan(&count)).To(Succeed())
		Expect(count).To(Equal(1))
		Expect(os.ReadFile(filepath.Join(dst, "data/files/file"))).To(Equal(data))
		Expect(s.Restore(ctx, dst, nil)).To(HaveOccurred())
	})

	It("quarantines damaged chunks and heals them on retry", func() {
		data := []byte("precious")
		writeTest(filepath.Join(src, "a"), data)
		p := publish()
		writeTest(s.object(digest(data)), []byte("corrupt!"))
		_, err := s.Verify(ctx, "test", p.ID)
		Expect(err).To(MatchError(ErrCorrupt))
		Expect(s.Restore(ctx, dst, nil)).To(MatchError(ContainSubstring("missing")))
		Expect(dst).NotTo(BeADirectory())
		_, sent, err := Publish(ctx, s, tree, policy)
		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(Equal(int64(len(data))))
		Expect(s.Restore(ctx, dst, nil)).To(Succeed())
	})

	It("keeps the latest, pinned and shared objects while expiring history", func() {
		name := filepath.Join(src, "a")
		writeTest(filepath.Join(src, "shared"), []byte("shared"))
		writeTest(name, []byte("old"))
		p := publish()
		Expect(s.Pin(ctx, "test", p.ID, true)).To(Succeed())
		writeTest(name, []byte("middle"))
		publish()
		writeTest(name, []byte("new"))
		publish()
		now = now.Add(96 * time.Hour)
		Expect(s.Prune(ctx)).To(Succeed())
		Expect(s.History(ctx, "test")).To(HaveLen(2))
		Expect(s.object(digest([]byte("middle")))).NotTo(BeAnExistingFile())
		Expect(s.Restore(ctx, dst, map[string]string{"test": p.ID})).To(Succeed())
		Expect(os.ReadFile(filepath.Join(dst, "data/a"))).To(Equal([]byte("old")))
		Expect(s.Pin(ctx, "test", p.ID, false)).To(Succeed())
		Expect(s.Prune(ctx)).To(Succeed())
		Expect(s.History(ctx, "test")).To(HaveLen(1))
	})

	It("checks the selected inventory and only restores selected bytes plus metadata", func() {
		writeTest(filepath.Join(src, "one.gguf"), []byte("one"))
		writeTest(filepath.Join(src, "two.gguf"), []byte("two"))
		writeTest(filepath.Join(src, "models.json"), []byte("{}"))
		tree.Roots[0].Metadata = func(name string) bool { return name == "models.json" }
		policy.Mode = Selected
		policy.Paths = []string{"one.gguf"}
		p := publish()
		Expect(p.References).To(Equal(1))
		Expect(s.Restore(ctx, dst, nil)).To(Succeed())
		Expect(filepath.Join(dst, "data/one.gguf")).To(BeAnExistingFile())
		Expect(filepath.Join(dst, "data/models.json")).To(BeAnExistingFile())
		Expect(filepath.Join(dst, "data/two.gguf")).NotTo(BeAnExistingFile())
		policy.Paths = []string{"no.gguf"}
		_, _, err := Publish(ctx, s, tree, policy)
		Expect(err).To(HaveOccurred())
	})

	It("rejects traversal, unsupported formats, invalid objects and broken JSON", func() {
		writeTest(filepath.Join(src, "cfg.json"), []byte("bad"))
		_, _, err := Publish(ctx, s, tree, policy)
		Expect(err).To(HaveOccurred())
		Expect(s.Put(ctx, "../file", []byte("a"))).To(MatchError(ErrInvalid))
		_, err = s.Missing(ctx, []string{"bad"})
		Expect(err).To(MatchError(ErrInvalid))
		for _, name := range []string{"../x", "a/../x", "/abs", "C:/file", "a\\b", "."} {
			Expect(safeName(name)).To(BeFalse())
		}
		_, err = s.Commit(ctx, Manifest{})
		Expect(err).To(MatchError(ErrUnsupported))
		Expect(s.History(ctx, "test")).To(BeEmpty())
		Expect(s.Restore(ctx, dst, nil)).To(MatchError(ErrMissing))
		_, err = os.Stat(dst)
		Expect(os.IsNotExist(err)).To(BeTrue())

	})

	It("starts the history window on replacement and never reuses a pinned receipt for a later revision", func() {
		file := filepath.Join(src, "file")
		writeTest(file, []byte("A"))
		first := publish()
		now = now.Add(45 * 24 * time.Hour)
		writeTest(file, []byte("B"))
		publish()
		Expect(s.Prune(ctx)).To(Succeed())
		Expect(s.History(ctx, "test")).To(HaveLen(2))
		Expect(s.Pin(ctx, "test", first.ID, true)).To(Succeed())
		writeTest(file, []byte("A"))
		next := publish()
		Expect(next.ID).NotTo(Equal(first.ID))
		Expect(next.ManifestSHA256).To(Equal(first.ManifestSHA256))
		Expect(next.Pinned).To(BeFalse())
		now = now.Add(3 * 24 * time.Hour)
		Expect(s.Prune(ctx)).To(Succeed())
		Expect(s.History(ctx, "test")).To(HaveLen(2))
		Expect(s.Pin(ctx, "test", first.ID, false)).To(Succeed())
		Expect(s.Prune(ctx)).To(Succeed())
		Expect(s.History(ctx, "test")).To(HaveLen(1))
		Expect(s.Restore(ctx, dst, nil)).To(Succeed())
	})
	It("keeps an active point when an interrupted transfer has a newer HEAD", func() {
		name := filepath.Join(src, "a")
		writeTest(name, []byte("active"))
		first := publish()
		writeTest(name, []byte("unpublished"))
		_, _, err := Publish(ctx, s, tree, policy)
		Expect(err).NotTo(HaveOccurred())
		now = now.Add(20 * 24 * time.Hour)
		Expect(s.Prune(ctx)).To(Succeed())
		Expect(s.Restore(ctx, dst, nil)).To(Succeed())
		Expect(os.ReadFile(filepath.Join(dst, "data/a"))).To(Equal([]byte("active")))
		Expect(s.History(ctx, "test")).To(ConsistOf(HaveField("ID", first.ID)))
		Expect(s.Latest(ctx, "test")).To(HaveField("ID", first.ID))
	})
	It("refuses to restore or prune when active membership cannot be verified", func() {
		writeTest(filepath.Join(src, "a"), []byte("safe"))
		r := publish()
		file := filepath.Join(s.root, "current.json")
		b, err := os.ReadFile(file)
		Expect(err).NotTo(HaveOccurred())
		writeTest(file, bytes.ReplaceAll(b, []byte(r.ID), []byte(strings.Repeat("0", 64))))
		now = now.Add(600 * 24 * time.Hour)
		Expect(s.Restore(ctx, dst, nil)).To(MatchError(ErrCorrupt))
		Expect(dst).NotTo(BeADirectory())
		Expect(s.Prune(ctx)).To(MatchError(ErrCorrupt))
		Expect(os.Remove(file)).To(Succeed())
		Expect(s.Prune(ctx)).To(MatchError(ErrMissing))
		Expect(s.object(digest([]byte("safe")))).To(BeAnExistingFile())
	})
	It("rejects collisions and dependency cycles across individually verified recovery points", func() {
		writeTest(filepath.Join(src, "doc"), []byte("a"))
		first := publish()
		other := testTree(GinkgoT().TempDir())
		other.Info.ID = "second"
		writeTest(filepath.Join(other.Roots[0].Dir, "doc"), []byte("b"))
		next, _, err := Publish(ctx, s, other, policy)
		Expect(err).NotTo(HaveOccurred())
		set := RecoverySet{Protocol: Protocol, Points: map[string]string{"test": first.ID, "second": next.ID}}
		Expect(s.Activate(ctx, set)).To(MatchError(ErrInvalid))
		Expect(s.Current(ctx)).To(HaveField("Points", HaveLen(1)))
		Expect(s.Restore(ctx, dst, set.Points)).To(HaveOccurred())
		Expect(dst).NotTo(BeADirectory())
		Expect(validateLayout(map[string]pointLayout{"a": {dependencies: []string{"b"}}, "b": {dependencies: []string{"a"}}})).To(MatchError(ErrInvalid))
		for _, files := range [][]string{{"foo", "foo/bar"}, {"foo/bar", "foo"}, {"recovery.json"}, {"recovery-set.json/other"}, {".a.manifest"}} {
			Expect(validateLayout(map[string]pointLayout{"a": {files: files}})).To(MatchError(ErrInvalid))
		}
	})
	It("repairs truncated chunks and keeps intact objects if a manifest lies about their size", func() {
		data := []byte("important")
		writeTest(filepath.Join(src, "asset"), data)
		r := publish()
		m, err := s.load(r)
		Expect(err).NotTo(HaveOccurred())
		m.Files[0].Size--
		_, err = s.Commit(ctx, m)
		Expect(err).To(MatchError(ErrCorrupt))
		key := digest(data)
		Expect(os.ReadFile(s.object(key))).To(Equal(data))
		writeTest(s.object(key), data[:1])
		_, _, err = Publish(ctx, s, tree, policy)
		Expect(err).To(MatchError(ErrCorrupt))
		Expect(s.Missing(ctx, []string{key})).To(ConsistOf(key))
		_, sent, err := Publish(ctx, s, tree, policy)
		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(Equal(int64(len(data))))
		now = now.Add(25 * time.Hour)
		Expect(s.Prune(ctx)).To(Succeed())
		Expect(s.object(key) + ".corrupt").NotTo(BeAnExistingFile())
		Expect(s.Restore(ctx, dst, nil)).To(Succeed())
		Expect(os.ReadFile(filepath.Join(dst, "data/asset"))).To(Equal(data))
	})
	It("reconstructs a sparse volume with trailing holes", func() {
		data := make([]byte, ChunkSize*2+123)
		data[0], data[ChunkSize-1] = 4, 5
		writeTest(filepath.Join(src, "volume"), data)
		publish()
		Expect(s.Restore(ctx, dst, nil)).To(Succeed())
		got, err := os.ReadFile(filepath.Join(dst, "data/volume"))
		Expect(err).NotTo(HaveOccurred())
		Expect(digest(got)).To(Equal(digest(data)))
	})

	It("refuses unmarked responses, redirects and an acknowledgement for a different set", func() {
		secret := strings.Repeat("s", 48)
		file := filepath.Join(GinkgoT().TempDir(), "key")
		writeTest(file, []byte(secret))
		for _, tc := range []struct {
			kind  string
			check error
		}{
			{"missing-marker", ErrUnsupported},
			{"different-ack", ErrCorrupt},
			{"redirect", nil},
		} {
			moved := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/moved" {
					moved <- struct{}{}
					return
				}
				if tc.kind == "redirect" {
					http.Redirect(w, r, "/moved", http.StatusTemporaryRedirect)
					return
				}
				if tc.kind != "missing-marker" {
					w.Header().Set("LocalAI-Replication", "1")
				}
				_, _ = w.Write([]byte(`"mismatched"`))
			}))
			peer, err := NewPeer(server.URL, file)
			Expect(err).NotTo(HaveOccurred())
			err = peer.Activate(ctx, RecoverySet{Protocol: Protocol, Points: map[string]string{}})
			server.Close()
			Expect(moved).To(BeEmpty())
			if tc.check == nil {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).To(MatchError(tc.check))
			}
		}
	})
	It("accepts only private pairing tokens and unambiguous destinations", func() {
		key := filepath.Join(GinkgoT().TempDir(), "key")
		for _, val := range []string{"too-short", strings.Repeat("x", 32) + " x", strings.Repeat("x", 515)} {
			writeTest(key, []byte(val))
			_, err := ReadToken(key)
			Expect(err).To(HaveOccurred())
		}
		for _, address := range []string{"http://localhost", "http://10.0.0.1", "https://host?param=1", "https://host#anchor", "ftp://127.0.0.1"} {
			Expect(CheckURL(address)).To(HaveOccurred())
		}
		Expect(CheckURL("http://[::1]:9000")).To(Succeed())
		if runtime.GOOS != "windows" {
			writeTest(key, []byte(strings.Repeat("x", 32)))
			Expect(os.Chmod(key, 0644)).To(Succeed())
			_, err := ReadToken(key)
			Expect(err).To(HaveOccurred())
		}
	})

	It("restores backend library names only for regular files inside the selected copy", func() {
		body := []byte("library")
		writeTest(filepath.Join(src, "lib", "file.so.3"), body)
		for name, dest := range map[string]string{
			"lib/file.so": "file.so.3", "file.so": "lib/file.so", "lib/alias": "../file.so",
			"absolute": "/etc/not-part-of-backup", "escape": "../outside", "loop": "loop", "broken": "missing", "dir": "lib",
		} {
			if err := os.Symlink(filepath.FromSlash(dest), filepath.Join(src, filepath.FromSlash(name))); err != nil {
				Skip("symbolic links unavailable")
			}
		}
		source := assets("core.backends", "Backends", src, "backends", nil)
		p, sent, err := Publish(ctx, s, source, policy)
		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(Equal(int64(len(body))))
		Expect(p.SkippedLinks).To(Equal(5))
		Expect(p.Files).To(Equal(4))
		Expect(p.Bytes).To(Equal(int64(len(body))))
		Expect(s.Verify(ctx, p.Dataset, p.ID)).To(HaveField("ID", p.ID))
		Expect(s.Restore(ctx, dst, map[string]string{p.Dataset: p.ID})).To(Succeed())
		for _, name := range []string{"file.so", "lib/file.so", "lib/alias"} {
			Expect(os.ReadFile(filepath.Join(dst, "backends", name))).To(Equal(body))
		}
		for _, name := range []string{"absolute", "escape", "loop", "broken", "dir"} {
			_, err := os.Lstat(filepath.Join(dst, "backends", name))
			Expect(os.IsNotExist(err)).To(BeTrue(), name)
		}
		policy.Mode = Selected
		policy.Paths = []string{"file.so"}
		_, _, err = Publish(ctx, s, source, policy)
		Expect(err).To(HaveOccurred())
		policy.Paths = []string{"lib"}
		selected, _, err := Publish(ctx, s, source, policy)
		Expect(err).NotTo(HaveOccurred())
		Expect(selected.Files).To(Equal(2))
		Expect(selected.SkippedLinks).To(Equal(7))
		policy.Mode = Inventory
		policy.Paths = nil
		inventory, _, err := Publish(ctx, s, source, policy)
		Expect(err).NotTo(HaveOccurred())
		Expect(inventory.SkippedLinks).To(Equal(8))
		Expect(inventory.References).To(Equal(1))
	})
	It("rejects link targets outside the asset set, references, indirect aliases and incorrect content hashes", func() {
		data := []byte("lib")
		sum := digest(data)
		Expect(s.Put(ctx, sum, data)).To(Succeed())
		base := File{Kind: Bytes, Path: "backends/a", Size: 3, SHA256: sum, Chunks: []string{sum}}
		alias := File{Kind: Link, Path: "backends/b", Target: "backends/a", SHA256: sum}
		m := Manifest{Envelope: Envelope{Dataset: "core.backends", Format: "tree", Version: 1, Protocol: Protocol, Mode: Full}, Files: []File{base, alias}}
		Expect(m.encode()).NotTo(BeEmpty())
		for _, path := range []string{"../a", "backends/../data/secret", "backends/missing", "backends/b", "/abs", "data/private"} {
			m.Files[1].Target = path
			_, err := s.Commit(ctx, m)
			Expect(err).To(MatchError(ErrInvalid))
		}
		m.Files[1] = alias
		m.Files[1].SHA256 = digest([]byte("wrong"))
		_, err := s.Commit(ctx, m)
		Expect(err).To(MatchError(ErrInvalid))
		m.Files[1] = alias
		m.Files[0].Kind = Reference
		m.Files[0].Chunks = nil
		m.Mode = Selected
		_, err = s.Commit(ctx, m)
		Expect(err).To(MatchError(ErrInvalid))
		m.Files[0] = base
		m.Dataset = "core.state"
		_, err = s.Commit(ctx, m)
		Expect(err).To(MatchError(ErrInvalid))
	})

	It("does not shorten retention or corrupt a receipt after the receiver clock rolls back", func() {
		writeTest(filepath.Join(src, "data"), []byte("a"))
		p := publish()
		now = now.Add(-time.Hour)
		_, err := s.Verify(ctx, p.Dataset, p.ID)
		Expect(err).To(HaveOccurred())
		Expect(s.Activate(ctx, RecoverySet{Protocol: Protocol, Points: map[string]string{}})).To(HaveOccurred())
		active, err := s.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(active.Points).To(HaveKeyWithValue(p.Dataset, p.ID))
		Expect(s.Latest(ctx, p.Dataset)).To(Equal(p))
	})

	It("refuses direct publication of disabled or externally monitored data before capture", func() {
		source := &signalledSource{Tree: tree}
		tree.Info.Modes = append(tree.Info.Modes, External)
		for _, mode := range []string{Off, External} {
			policy.Mode = mode
			_, sent, err := Publish(ctx, s, source, policy)
			Expect(err).To(MatchError(ErrInvalid))
			Expect(sent).To(BeZero())
			Expect(source.runs.Load()).To(BeZero())
		}
	})
})
