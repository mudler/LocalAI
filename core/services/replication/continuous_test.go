// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mudler/LocalAI/pkg/fsperm"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

// The production entry point dispatches the same worker before parsing flags.
func TestMain(m *testing.M) {
	if !RunWALWorker() {
		os.Exit(m.Run())
	}
}

var _ = Describe("Continuous replication", func() {
	var store *Store
	var src, state string
	var tree *Tree
	var db *sql.DB
	var peer *Peer
	var disconnected atomic.Bool
	ctx := context.Background()
	BeforeEach(func() {
		var err error
		disconnected.Store(false)
		store, err = OpenStore(GinkgoT().TempDir(), 0)
		Expect(err).NotTo(HaveOccurred())
		key := strings.Repeat("s", 40)
		handler := store.Handler(key)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if disconnected.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			handler.ServeHTTP(w, r)
		}))
		DeferCleanup(server.Close)
		token := filepath.Join(GinkgoT().TempDir(), "token")
		writeTest(token, []byte(key))
		Expect(fsperm.Restrict(token)).To(Succeed())
		peer, err = NewPeer(server.URL, token)
		Expect(err).NotTo(HaveOccurred())
		state, src = GinkgoT().TempDir(), GinkgoT().TempDir()
		tree = testTree(src)
		tree.Info.Default.Continuous = true
		tree.Info.Default.Required = true
		tree.Info.Default.IntervalSeconds = 3600
		tree.Roots[0].CoreDB = []string{"db.sqlite"}
	})
	open := func(dsn string) {
		GinkgoHelper()
		conn, err := sqlitedb.Open(filepath.Join(src, "db.sqlite")+dsn, &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		db, err = conn.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(db.Close)
		_, err = db.Exec("CREATE TABLE messages(id INTEGER PRIMARY KEY, body BLOB)")
		Expect(err).NotTo(HaveOccurred())
		_, err = db.Exec("INSERT INTO messages VALUES (1,randomblob(262144))")
		Expect(err).NotTo(HaveOccurred())
	}
	restore := func(point string, count int) string {
		GinkgoHelper()
		dir := filepath.Join(GinkgoT().TempDir(), "recovery")
		Expect(store.Restore(ctx, dir, map[string]string{"test": point})).To(Succeed())
		out, err := sql.Open("sqlite", sqliteReadOnlyURI(filepath.Join(dir, "data", "db.sqlite")))
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = out.Close() }()
		var n int
		Expect(out.QueryRow("SELECT count(*) FROM messages").Scan(&n)).To(Succeed())
		Expect(n).To(Equal(count))
		return dir
	}
	It("ships only new committed LTX files, keeps old history restorable and repairs a damaged delta", func() {
		open("")
		pool := &walPool{ctx: ctx, base: state}
		DeferCleanup(pool.close)
		previous := make(fileIndex)
		sync := func() (Receipt, int64, File) {
			GinkgoHelper()
			current := make(fileIndex)
			r, sent, err := publish(ctx, peer, tree, tree.Info.Default, previous, current, pool)
			Expect(err).NotTo(HaveOccurred())
			previous = current
			m, err := store.load(r)
			Expect(err).NotTo(HaveOccurred())
			Expect(m.Files).To(HaveLen(1))
			Expect(m.Files[0].Kind).To(Equal(SQLiteLTX))
			Expect(peer.Activate(ctx, RecoverySet{Protocol: Protocol, Points: map[string]string{"test": r.ID}})).To(Succeed())
			return r, sent, m.Files[0]
		}
		first, initial, base := sync()
		Expect(first.SQLiteStreams).To(Equal(1))
		Expect(initial).To(BeNumerically(">", 250000))
		Expect(base.LTX).To(HaveLen(1))
		_, err := db.Exec("INSERT INTO messages VALUES (2,'confirmed')")
		Expect(err).NotTo(HaveOccurred())
		tx, err := db.Begin()
		Expect(err).NotTo(HaveOccurred())
		_, err = tx.Exec("INSERT INTO messages VALUES (3,'discard')")
		Expect(err).NotTo(HaveOccurred())
		Expect(tx.Rollback()).To(Succeed())
		second, delta, updated := sync()
		Expect(updated.LTX).To(HaveLen(2))
		Expect(updated.LTX[0]).To(Equal(base.LTX[0]))
		gap := updated
		gap.LTX = slices.Clone(updated.LTX)
		gap.LTX[1].MinTXID++
		gap.LTX[1].MaxTXID++
		gap.SHA256 = planHash(gap.LTX)
		Expect(gap.validateLTX()).To(MatchError(ErrInvalid))
		Expect(delta).To(BeNumerically(">", 0))
		Expect(delta).To(BeNumerically("<", initial/4))
		restore(first.ID, 1)
		restore(second.ID, 2)
		same, n, _ := sync()
		Expect(same.ID).To(Equal(second.ID))
		Expect(n).To(BeZero())
		writeTest(store.object(updated.LTX[1].Chunks[0]), []byte("damaged"))
		_, err = store.Verify(ctx, "test", second.ID)
		Expect(errors.Is(err, ErrCorrupt)).To(BeTrue())
		previous = nil
		_, repaired, _ := sync()
		Expect(repaired).To(Equal(delta))
		// Expire the first point and the upload grace period. The active
		// point still needs every chunk of the original base snapshot.
		store.now = func() time.Time { return time.Now().UTC().AddDate(0, 0, 5) }
		Expect(store.Prune(ctx)).To(Succeed())
		Expect(store.History(ctx, "test")).To(ConsistOf(HaveField("ID", second.ID)))
		restore(second.ID, 2)
	})
	It("compacts busy WAL streams without re-uploading the base and recovers after a worker restart", func() {
		open("")
		pool := &walPool{ctx: ctx, base: state}
		DeferCleanup(pool.close)
		file := filepath.Join(src, "db.sqlite")
		previous := make(fileIndex)
		first, _, err := publish(ctx, peer, tree, tree.Info.Default, nil, previous, pool)
		Expect(err).NotTo(HaveOccurred())
		// More changes than the receiver allows as separate inputs.
		const writes = maxSegments + 1
		for i := range writes {
			_, err = db.Exec("INSERT INTO messages VALUES (?, 'another commit')", i+2)
			Expect(err).NotTo(HaveOccurred())
			_, err = pool.plan(ctx, file)
			Expect(err).NotTo(HaveOccurred())
		}
		point, sent, err := publish(ctx, peer, tree, tree.Info.Default, previous, make(fileIndex), pool)
		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeNumerically("<", 65536))
		m, err := store.load(point)
		Expect(err).NotTo(HaveOccurred())
		Expect(len(m.Files[0].LTX)).To(BeNumerically("<", maxSegments))
		Expect(m.Files[0].LTX[1].MaxTXID).To(BeNumerically(">", m.Files[0].LTX[1].MinTXID))
		restore(first.ID, 1)
		restore(point.ID, writes+1)
		pool.stop()
		_, err = db.Exec("INSERT INTO messages(body) VALUES ('post restart')")
		Expect(err).NotTo(HaveOccurred())
		after, _, err := publish(ctx, peer, tree, tree.Info.Default, previous, nil, pool)
		Expect(err).NotTo(HaveOccurred())
		restore(after.ID, writes+2)
	})

	It("preserves rollback journals and never streams ordinary uploaded database bytes", func() {
		open("?_journal_mode=DELETE")
		tree.Roots[0].Databases = false
		writeTest(filepath.Join(src, "attachment.sqlite"), []byte("SQLite format 3\x00contents"))
		r, _, err := Publish(ctx, peer, tree, tree.Info.Default)
		Expect(err).NotTo(HaveOccurred())
		m, err := store.load(r)
		Expect(err).NotTo(HaveOccurred())
		Expect(m.Files).To(HaveLen(2))
		Expect(m.Files[0].Kind).To(Equal(Bytes))
		Expect(m.Files[1].Kind).To(Equal(SQLite))
		var mode string
		Expect(db.QueryRow("PRAGMA journal_mode").Scan(&mode)).To(Succeed())
		Expect(mode).To(Equal("delete"))
		restore(r.ID, 1)
	})

	It("catches up after a receiver outage, watches new subdirectories and stops on opt-out", func() {
		open("")
		c, err := New(state, peer, func(context.Context) ([]Provider, error) { return []Provider{tree}, nil })
		Expect(err).NotTo(HaveOccurred())
		status := c.Status()
		status.Settings.Enabled = true
		status.Settings.ProtectWrites = true
		status.Settings.GraceSeconds = 0
		Expect(c.Configure(status.Settings, status.Revision)).To(Succeed())
		run, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.Run(run)
		}()
		DeferCleanup(func() {
			stop()
			Eventually(done, 5*time.Second).Should(BeClosed())
		})
		current := func() string {
			if c.Blocked() {
				return ""
			}
			set, _ := store.Current(ctx)
			return set.Points["test"]
		}
		Eventually(current, 10*time.Second).ShouldNot(BeEmpty())
		first := current()
		disconnected.Store(true)
		_, err = db.Exec("INSERT INTO messages VALUES (2,'offline')")
		Expect(err).NotTo(HaveOccurred())
		Eventually(c.Blocked, 8*time.Second).Should(BeTrue())
		old, err := store.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(old.Points["test"]).To(Equal(first))
		disconnected.Store(false)
		// The one-hour scheduled scan cannot account for this retry.
		Eventually(current, 12*time.Second).ShouldNot(Or(BeEmpty(), Equal(first)))
		second := current()
		restore(second, 2)

		path := filepath.Join(src, "new", "nested", "file")
		writeTest(path, []byte("hello"))
		Eventually(current, 8*time.Second).ShouldNot(Or(BeEmpty(), Equal(second)))
		third := current()
		dir := restore(third, 2)
		Expect(os.ReadFile(filepath.Join(dir, "data", "new", "nested", "file"))).To(Equal([]byte("hello")))
		// A tool preserving timestamps can replace the contents without
		// changing the metadata used by the scheduled scan.
		info, err := os.Stat(path)
		Expect(err).NotTo(HaveOccurred())
		writeTest(path, []byte("world"))
		Expect(os.Chtimes(path, info.ModTime(), info.ModTime())).To(Succeed())
		Eventually(current, 8*time.Second).ShouldNot(Or(BeEmpty(), Equal(third)))
		edited := current()
		dir = restore(edited, 2)
		Expect(os.ReadFile(filepath.Join(dir, "data", "new", "nested", "file"))).To(Equal([]byte("world")))
		Expect(os.Remove(path)).To(Succeed())
		Eventually(current, 8*time.Second).ShouldNot(Or(BeEmpty(), Equal(edited)))
		latest := current()
		dir = restore(latest, 2)
		Expect(filepath.Join(dir, "data", "new", "nested", "file")).NotTo(BeAnExistingFile())
		status = c.Status()
		status.Settings.Enabled = false
		Expect(c.Configure(status.Settings, status.Revision)).To(Succeed())
		Eventually(func() []string {
			dirs, _ := filepath.Glob(filepath.Join(state, ".wal-*"))
			return dirs
		}, 5*time.Second).Should(BeEmpty())
		Expect(current()).To(Equal(latest))
	})
})
