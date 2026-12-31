// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type testObjects map[string]string

func (o testObjects) List(context.Context, string) ([]string, error) {
	var keys []string
	for k := range o {
		keys = append(keys, k)
	}
	return keys, nil
}
func (o testObjects) Get(_ context.Context, key string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(o[key])), nil
}

type countedObjects struct {
	testObjects
	reads int
}

func (o *countedObjects) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	o.reads++
	return o.testObjects.Get(ctx, key)
}

func fixtureJournal(dir string, m contract.Manifest) {
	GinkgoHelper()
	raw, err := json.Marshal(map[string]any{"Addons": map[string]any{m.ID: map[string]any{
		"Installed": true, "Generation": 2, "Generations": []any{map[string]any{"Number": 2, "Receipt": map[string]any{"Manifest": m}}},
	}}})
	Expect(err).NotTo(HaveOccurred())
	writeTest(filepath.Join(dir, "journal.json"), raw)
}

var _ = Describe("LocalAI dataset adapters", func() {
	var store *Store
	var local Local
	var src, restore string
	ctx := context.Background()
	BeforeEach(func() {
		var err error
		store, err = OpenStore(GinkgoT().TempDir(), 1)
		Expect(err).NotTo(HaveOccurred())
		src = GinkgoT().TempDir()
		local = Local{Data: src}
		restore = filepath.Join(GinkgoT().TempDir(), "restored")
	})
	coordinator := func() *Coordinator {
		GinkgoHelper()
		c, err := New(GinkgoT().TempDir(), store, local.Providers)
		Expect(err).NotTo(HaveOccurred())
		st := c.Status()
		st.Settings.Enabled = true
		Expect(c.Configure(st.Settings, st.Revision)).To(Succeed())
		return c
	}
	It("partitions nested roots, per-account collections and uploads while excluding logs, secrets used for pairing and scratch state", func() {
		local.Configuration = filepath.Join(src, "config")
		local.Uploads = filepath.Join(src, "upload")
		local.Content = filepath.Join(src, "output")
		local.Models = filepath.Join(src, "models")
		local.Backends = filepath.Join(src, "backends")
		local.TokenFile = filepath.Join(src, "config", "pairing-secret")
		for _, f := range []string{"config/pairing-secret", "users/u/settings", "users/u/collections/index", "assets/a", "users/u/assets/b", "collections/index", "output/image", "upload/user.db", "backend-logs/job", "traces/record", "replication/state.json", "cache/model", "models/model.gguf", "backends/lib.so", "chats/blobs/example", "trailing-shm"} {
			writeTest(filepath.Join(src, f), []byte("SQLite format 3\x00raw file"))
		}
		writeTest(filepath.Join(src, "config/runtime_settings.json"), []byte("{}"))
		writeTest(filepath.Join(src, "models/config.yaml"), []byte("name: sample"))
		c := coordinator()
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(store.Restore(ctx, restore, nil)).To(Succeed())
		for _, f := range []string{"configuration/runtime_settings.json", "data/users/u/settings", "data/users/u/collections/index", "data/assets/a", "data/users/u/assets/b", "data/collections/index", "uploads/user.db", "data/chats/blobs/example", "data/trailing-shm", "content/image", "models/config.yaml"} {
			Expect(filepath.Join(restore, f)).To(BeAnExistingFile(), f)
		}
		for _, f := range []string{"configuration/pairing-secret", "data/backend-logs/job", "data/traces/record", "data/replication/state.json", "data/cache/model", "models/model.gguf", "backends/lib.so", "data/upload/user.db"} {
			Expect(filepath.Join(restore, f)).NotTo(BeAnExistingFile(), f)
		}
		p, names, err := store.ModelNames(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(names).To(Equal([]string{"sample"}))
		Expect(p.References).To(Equal(1))
		Expect(c.History(ctx, "core.uploads")).To(HaveLen(1))
		st := c.Status()
		st.Settings.Policies["core.collections"] = Policy{Mode: Off, IntervalSeconds: 60}
		Expect(c.Configure(st.Settings, st.Revision)).To(Succeed())
		Expect(c.Sync(ctx)).To(Succeed())
		second := restore + "2"
		Expect(store.Restore(ctx, second, nil)).To(Succeed())
		Expect(filepath.Join(second, "data/users/u/settings")).To(BeAnExistingFile())
		Expect(filepath.Join(second, "data/users/u/collections/index")).NotTo(BeAnExistingFile())
	})
	It("handles external collection and SQLite directories and object-store workspaces, including a live WAL", func() {
		local.Collections = GinkgoT().TempDir()
		local.CollectionDB = GinkgoT().TempDir()
		writeTest(filepath.Join(local.Collections, "users/u/collections/index"), []byte("index"))
		writeTest(filepath.Join(local.CollectionDB, "document"), []byte("doc"))
		path := filepath.Join(GinkgoT().TempDir(), "account.db")
		local.Database = "file:" + filepath.ToSlash(path) + "?_busy_timeout=5000"
		db, err := sql.Open("sqlite", path)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = db.Close() }()
		data := "workspace"
		sha := digest([]byte(data))
		_, err = db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE studio_ws_nodes(blob TEXT);INSERT INTO studio_ws_nodes VALUES (?)", sha)
		Expect(err).NotTo(HaveOccurred())
		objects := testObjects{"workspace/blobs/" + sha: data}
		local.Objects = objects
		c := coordinator()
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(store.Restore(ctx, restore, nil)).To(Succeed())
		Expect(filepath.Join(restore, "database/account.db")).To(BeAnExistingFile())
		Expect(filepath.Join(restore, "database/account.db-wal")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(restore, "collections-state/users/u/collections/index")).To(BeAnExistingFile())
		Expect(filepath.Join(restore, "collections-db/document")).To(BeAnExistingFile())
		Expect(os.ReadFile(filepath.Join(restore, "data/chats/blobs", sha[:2], sha[2:4], sha))).To(Equal([]byte(data)))
		objects["workspace/blobs/"+sha] = "wrong"
		Expect(c.Sync(ctx)).To(MatchError(ContainSubstring(ErrCorrupt.Error())))
		delete(objects, "workspace/blobs/"+sha)
		Expect(c.Sync(ctx)).To(HaveOccurred())
	})
	It("groups each tenant with its referenced files and uses a read transaction on the active publisher store", func() {
		dir := filepath.Join(src, "addons")
		m := contract.Manifest{ID: "notes", DataFormat: contract.VersionRange{Min: 1, Max: 3}, Data: &contract.DataSettings{
			Cache: []string{"cache"}, Replication: []contract.ReplicaDataset{
				{ID: "tenant", Path: "orgs", Each: true, Attachments: &contract.ReplicaAttachments{Database: "books.db", Directory: "files", Table: "files", Filename: "stored", SHA256: "sha256"}},
				{ID: "metrics", Path: "stats", Optional: true, JSON: true},
			},
		}}
		fixtureJournal(dir, m)
		owner, err := publishers.Open(dir)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = owner.Close() }()
		local.BackupPublishers = owner.BackupFile
		base := filepath.Join(dir, "data/notes")
		writeTest(filepath.Join(dir, "packages/notes/tool"), []byte("package"))
		writeTest(filepath.Join(base, "stats/count.json"), []byte("{}"))
		writeTest(filepath.Join(base, "cache/index"), []byte("cache"))
		writeTest(filepath.Join(base, "orgs/.new-partial/db"), []byte("not ready"))
		file := filepath.Join(base, "orgs/one/files/doc.db")
		content := []byte("SQLite format 3\x00opaque attachment")
		writeTest(file, content)
		db := testDB(filepath.Join(base, "orgs/one/books.db"))
		_, err = db.Exec("CREATE TABLE files(stored TEXT,sha256 TEXT)")
		Expect(err).NotTo(HaveOccurred())
		_, err = db.Exec("INSERT INTO files VALUES('doc.db',?)", digest(content))
		Expect(err).NotTo(HaveOccurred())
		c := coordinator()
		Expect(c.Sync(ctx)).To(Succeed())
		set, err := store.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(set.Points).To(HaveKey("addons.notes.tenant.one"))
		Expect(set.Points).NotTo(HaveKey("addons.notes.metrics"))
		Expect(store.Latest(ctx, "addons.notes.tenant.one")).To(HaveField("Version", uint64(3)))
		Expect(store.Restore(ctx, restore, map[string]string{"addons.notes.tenant.one": ""})).To(HaveOccurred())
		Expect(store.Restore(ctx, restore, nil)).To(Succeed())
		Expect(os.ReadFile(filepath.Join(restore, "data/addons/data/notes/orgs/one/files/doc.db"))).To(Equal(content))
		Expect(filepath.Join(restore, "data/addons/data/notes/cache/index")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(restore, "data/addons/data/notes/stats/count.json")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(restore, "data/addons/packages/notes/tool")).To(BeAnExistingFile())
		Expect(checkBolt(filepath.Join(restore, "data/addons/trusted-publishers.db"))).To(Succeed())
		st := c.Status()
		st.Settings.Policies["addons.notes"] = Policy{Mode: Off, IntervalSeconds: 5}
		Expect(c.Configure(st.Settings, st.Revision)).To(HaveOccurred())
	})
	It("refuses ambiguous source roots, escaped group folders, unowned stores and memory databases", func() {
		_, err := (Local{}).Providers(ctx)
		Expect(err).To(HaveOccurred())
		local.Models = src
		_, err = local.Providers(ctx)
		Expect(err).To(HaveOccurred())
		_, err = sqlitePath(":memory:")
		Expect(err).To(HaveOccurred())
		dir := filepath.Join(src, "addons")
		fixtureJournal(dir, contract.Manifest{ID: "notes"})
		_, err = OpenStore(src, 1)
		Expect(err).To(HaveOccurred())
		if err = os.Symlink(GinkgoT().TempDir(), filepath.Join(dir, "data")); err != nil {
			Skip("symbolic links unavailable")
		}
		local.Models = ""
		_, err = local.Providers(ctx)
		Expect(err).To(MatchError(ErrInvalid))
	})
	It("only accepts a semantic validation when the registered format and version agree", func() {
		local.Configuration = GinkgoT().TempDir()
		file := filepath.Join(local.Configuration, "runtime_settings.json")
		writeTest(file, []byte("{\"threads\":\"wrong type\"}"))
		c := coordinator()
		v := ValidateFunc(func(_ context.Context, _ Manifest, files fs.FS) error {
			raw, err := fs.ReadFile(files, "configuration/runtime_settings.json")
			if err != nil {
				return err
			}
			var cfg struct{ Threads int }
			return json.Unmarshal(raw, &cfg)
		})
		Expect(store.RegisterValidator(ConfigurationFormat, 2, v)).To(Succeed())
		Expect(c.Sync(ctx)).To(MatchError(ContainSubstring(ErrUnsupported.Error())))
		Expect(store.RegisterValidator(ConfigurationFormat, 1, v)).To(Succeed())
		Expect(store.RegisterValidator(ConfigurationFormat, 1, v)).To(MatchError(ErrConflict))
		Expect(c.Sync(ctx)).To(MatchError(ContainSubstring(ErrCorrupt.Error())))
		writeTest(file, []byte("{\"threads\":4}"))
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(store.Restore(ctx, restore, nil)).To(Succeed())
	})
	It("monitors only configured PostgreSQL standbys and never treats an external database as a recoverable file", func() {
		local.Database = "postgres://example/db"
		local.CollectionPostgres = "postgres://other/collections"
		local.CollectionStandby = "standby"
		c := coordinator()
		policies := c.Status().Settings.Policies
		Expect(policies["core.postgres"].Mode).To(Equal(Off))
		Expect(policies["core.collection-postgres"].Mode).To(Equal(External))
		p := &Postgres{}
		_, err := p.Check(ctx)
		Expect(err).To(HaveOccurred())
		Expect(errors.Is(p.Capture(ctx, Policy{}, nil), ErrUnsupported)).To(BeTrue())
	})
	It("watches a model directory and cancels the watch on shutdown", func() {
		a := assets("core.models", "Models", src, "models", modelMetadata)
		done := make(chan error, 1)
		run, cancel := context.WithCancel(ctx)
		defer cancel()
		changed := make(chan struct{}, 1)
		go func() { done <- a.Subscribe(run, func() { changed <- struct{}{} }) }()
		// A change may precede the watch on a busy host.
		for i := 0; i < 3; i++ {
			time.Sleep(60 * time.Millisecond)
			writeTest(filepath.Join(src, "a.yaml"), []byte("name: foo\n"))
		}
		Eventually(changed, 5*time.Second).Should(Receive())
		cancel()
		Eventually(done).Should(Receive(MatchError(context.Canceled)))
	})

	It("protects trust decisions before the first install and won't replace an existing journal with an empty one", func() {
		dir := filepath.Join(src, "addons")
		Expect(os.Mkdir(dir, 0700)).To(Succeed())
		owner, err := publishers.Open(dir)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = owner.Close() }()
		local.BackupPublishers = owner.BackupFile
		writeTest(filepath.Join(dir, "host-settings.json"), []byte("{}"))
		writeTest(filepath.Join(dir, ".journal-pending"), []byte("partial"))
		c := coordinator()
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(store.Restore(ctx, restore, nil)).To(Succeed())
		Expect(checkBolt(filepath.Join(restore, "data/addons/trusted-publishers.db"))).To(Succeed())
		Expect(filepath.Join(restore, "data/addons/host-settings.json")).To(BeAnExistingFile())
		Expect(filepath.Join(restore, "data/addons/.journal-pending")).NotTo(BeAnExistingFile())
		fixtureJournal(dir, contract.Manifest{ID: "notes"})
		old := c.providers["core.addons"]
		_, _, err = Publish(ctx, store, old, old.Dataset().Default)
		Expect(err).To(MatchError(ContainSubstring("journal changed")))
		writeTest(filepath.Join(dir, "data/notes/note"), []byte("text"))
		Expect(c.Sync(ctx)).To(Succeed())
		last, err := store.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.Rename(filepath.Join(dir, "journal.json"), filepath.Join(src, "lost"))).To(Succeed())
		Expect(c.Sync(ctx)).To(MatchError(ContainSubstring("missing add-on journal")))
		Expect(store.Current(ctx)).To(Equal(last))
	})
	It("keeps the last populated uploads and lazy add-on data when their directories disappear", func() {
		local.Uploads = filepath.Join(src, "uploads")
		dir := filepath.Join(src, "addons")
		notes := filepath.Join(dir, "data", "notes")
		fixtureJournal(dir, contract.Manifest{ID: "notes"})
		writeTest(filepath.Join(local.Uploads, "user"), []byte("text"))
		c := coordinator()
		Expect(c.Sync(ctx)).To(Succeed())
		writeTest(filepath.Join(notes, "note"), []byte("private"))
		Expect(c.Sync(ctx)).To(Succeed())
		for _, dir := range []string{local.Uploads, notes} {
			previous, err := store.Current(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(os.Rename(dir, dir+".missing")).To(Succeed())
			Expect(errors.Is(c.Sync(ctx), fs.ErrNotExist)).To(BeTrue())
			Expect(store.Current(ctx)).To(Equal(previous))
			Expect(os.Rename(dir+".missing", dir)).To(Succeed())
			Expect(c.Sync(ctx)).To(Succeed())
		}
	})
	It("partitions a custom vector directory nested inside its external collection owner", func() {
		local.Collections = GinkgoT().TempDir()
		local.CollectionDB = filepath.Join(local.Collections, "assets", "custom")
		writeTest(filepath.Join(local.CollectionDB, "index"), []byte("vector"))
		writeTest(filepath.Join(local.Collections, "assets", "source"), []byte("text"))
		c := coordinator()
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(store.Restore(ctx, restore, nil)).To(Succeed())
		Expect(filepath.Join(restore, "collections-db/index")).To(BeAnExistingFile())
		Expect(filepath.Join(restore, "collections-state/assets/source")).To(BeAnExistingFile())
		Expect(filepath.Join(restore, "collections-state/assets/custom/index")).NotTo(BeAnExistingFile())
	})

	It("checks workspace membership each poll but downloads only new blobs until a manual check", func() {
		objects := &countedObjects{testObjects: testObjects{}}
		local.Objects = objects
		newObject := func(data string) string {
			key := workspacePrefix + digest([]byte(data))
			objects.testObjects[key] = data
			return key
		}
		first := newObject("first")
		c := coordinator()
		now := time.Now().UTC()
		c.now = func() time.Time { return now }
		status := c.Status()
		policy := status.Settings.Policies["core.state"]
		policy.Continuous = true
		policy.IntervalSeconds = 3600
		status.Settings.Policies["core.state"] = policy
		Expect(c.Configure(status.Settings, status.Revision)).To(Succeed())
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(objects.reads).To(Equal(1))
		poll := func() {
			GinkgoHelper()
			now = now.Add(4 * time.Second)
			Expect(c.jobs("schedule")).To(BeEmpty())
			now = now.Add(time.Second)
			jobs := c.jobs("schedule")
			Expect(jobs).To(HaveLen(1))
			Expect(jobs[0](ctx)).To(Succeed())
			Expect(c.publishSet(ctx)).To(Succeed())
		}
		writeTest(filepath.Join(src, "settings"), []byte("changed"))
		poll()
		Expect(objects.reads).To(Equal(1))
		newObject("new")
		poll()
		Expect(objects.reads).To(Equal(2))
		Expect(store.Latest(ctx, "core.state")).To(HaveField("Files", 3))
		delete(objects.testObjects, first)
		poll()
		Expect(objects.reads).To(Equal(2))
		Expect(store.Latest(ctx, "core.state")).To(HaveField("Files", 2))
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(objects.reads).To(Equal(3))
		for _, run := range c.jobs("verify") {
			Expect(run(ctx)).To(Succeed())
		}
		Expect(objects.reads).To(Equal(4))
	})
})
