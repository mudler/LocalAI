package store_test

import (
	"context"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/studio/connsets"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/store/storetest"
)

// openSQLite opens a file database the way LocalAI does in production: the
// pure-Go driver, a busy timeout, and the write lock taken at BEGIN.
//
// A spec that changes the table by hand and then starts a second store opens
// the file again for that store, as a restart does. The connections of the
// first pool still hold the old schema: a "SELECT *" prepared there runs
// against the new one, and the driver then pairs the old column names with
// the new values (the Scan error on egress_rev that came and went with the
// load of the machine).
func openSQLite(path string) *gorm.DB {
	db, err := auth.OpenSQLiteFile(path)
	Expect(err).NotTo(HaveOccurred())
	sqlDB, err := db.DB()
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() { _ = sqlDB.Close() })
	return db
}

var _ = Describe("the GORM store on SQLite", func() {
	storetest.Run(func() store.Store {
		s, err := store.NewGORM(openSQLite(filepath.Join(GinkgoT().TempDir(), "studio.db")))
		Expect(err).NotTo(HaveOccurred())
		return s
	})

	// An in-memory database has a pool of one connection: a query that goes to
	// the pool while a transaction holds that connection waits for ever.
	It("claims a limited turn and joins the line on a pool of one connection", func() {
		db, err := auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = sqlDB.Close() })
		s, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, id := range []string{"c1", "c2"} {
			Expect(s.CreateChat(ctx, session.ChatRecord{ID: id, Principal: "alice", Created: time.Now(), Updated: time.Now()})).To(Succeed())
		}
		Expect(s.ClaimTurnFor(ctx, "alice", "c1", "r1", store.RunLimits{Agent: "ag1", AgentAtOnce: 1})).To(Succeed())
		_, err = s.JoinWaitLine(ctx, "alice", "c2", "ag1", 2, time.Minute)
		Expect(err).NotTo(HaveOccurred())
	})

	It("reads the other turns when the trace row of one is damaged", func() {
		db := openSQLite(filepath.Join(GinkgoT().TempDir(), "studio.db"))
		s, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		ctx := context.Background()
		newChat(s, "c1")
		for turn := 1; turn <= 3; turn++ {
			Expect(s.PutTrace(ctx, "alice", "c1", session.TurnTrace{Turn: turn})).To(Succeed())
		}
		Expect(db.Exec("UPDATE studio_traces SET body = '{' WHERE turn = 2").Error).To(Succeed())
		Expect(storetest.Traces(ctx, s, "alice", "c1")).To(Equal([]session.TurnTrace{{Turn: 1}, {Turn: 3}}))
		_, ok, err := s.TurnTrace(ctx, "alice", "c1", 2)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
	})

	// Two frontends on one database: the floor is in the row of the chat.
	It("refuses the trace of a turn that another store removed", func() {
		path := filepath.Join(GinkgoT().TempDir(), "studio.db")
		first, err := store.NewGORM(openSQLite(path))
		Expect(err).NotTo(HaveOccurred())
		second, err := store.NewGORM(openSQLite(path))
		Expect(err).NotTo(HaveOccurred())
		ctx := context.Background()
		newChat(first, "c1")
		_, err = first.AppendEntry(ctx, "c1", session.Entry{Turn: 1, Role: session.RoleUser, Text: "x"})
		Expect(err).NotTo(HaveOccurred())
		Expect(second.TruncateEntries(ctx, "alice", "c1", 0)).To(Succeed())
		Expect(first.PutTrace(ctx, "alice", "c1", session.TurnTrace{Turn: 1})).To(Succeed())
		Expect(storetest.Traces(ctx, first, "alice", "c1")).To(BeEmpty())
	})

	It("reads a chat stored before the ScopedAgent column as not scoped", func() {
		path := filepath.Join(GinkgoT().TempDir(), "studio.db")
		db := openSQLite(path)
		first, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		Expect(first.CreateChat(context.Background(), session.ChatRecord{ID: "old", Principal: "alice", Title: "Old", Created: time.Now(), Updated: time.Now()})).To(Succeed())
		// The table as it was before the column.
		Expect(db.Exec("ALTER TABLE studio_chats DROP COLUMN scoped_agent").Error).To(Succeed())
		second, err := store.NewGORM(openSQLite(path))
		Expect(err).NotTo(HaveOccurred())
		got, err := second.GetChat(context.Background(), "alice", "old")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.ScopedAgent).To(BeFalse())
	})

	It("reads a chat stored before the collections column as unrestricted", func() {
		path := filepath.Join(GinkgoT().TempDir(), "studio.db")
		db := openSQLite(path)
		first, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		Expect(first.CreateChat(context.Background(), session.ChatRecord{ID: "old", Principal: "alice", Title: "Old", Created: time.Now(), Updated: time.Now()})).To(Succeed())
		Expect(db.Exec("ALTER TABLE studio_chats DROP COLUMN collections").Error).To(Succeed())
		second, err := store.NewGORM(openSQLite(path))
		Expect(err).NotTo(HaveOccurred())
		got, err := second.GetChat(context.Background(), "alice", "old")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Collections).To(BeNil())
		Expect(second.SetCollections(context.Background(), "alice", "old", []string{"a"})).To(Succeed())
		got, _ = second.GetChat(context.Background(), "alice", "old")
		Expect(got.Collections).To(Equal([]string{"a"}))
	})

	It("reads a chat stored before the project columns as in no project", func() {
		path := filepath.Join(GinkgoT().TempDir(), "studio.db")
		db := openSQLite(path)
		first, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		Expect(first.CreateChat(context.Background(), session.ChatRecord{ID: "old", Principal: "alice", Title: "Old", Created: time.Now(), Updated: time.Now()})).To(Succeed())
		// The table as it was before the columns.
		Expect(db.Exec("DROP INDEX idx_studio_chats_project_id").Error).To(Succeed())
		Expect(db.Exec("ALTER TABLE studio_chats DROP COLUMN project_id").Error).To(Succeed())
		Expect(db.Exec("ALTER TABLE studio_chats DROP COLUMN pulled_projects").Error).To(Succeed())
		second, err := store.NewGORM(openSQLite(path))
		Expect(err).NotTo(HaveOccurred())
		got, err := second.GetChat(context.Background(), "alice", "old")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.ProjectID).To(BeEmpty())
		Expect(got.PulledProjects).To(BeNil())
		Expect(second.SetProject(context.Background(), "alice", "old", "p")).To(Succeed())
	})

	It("keeps the tool names of a sub-agent, and reads a chat stored before the column as having none", func() {
		path := filepath.Join(GinkgoT().TempDir(), "studio.db")
		db := openSQLite(path)
		first, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		ctx := context.Background()
		Expect(first.CreateChat(ctx, session.ChatRecord{ID: "kid", Principal: "alice", Kind: session.KindSubAgent, ParentID: "p",
			AllowedTools: []string{"get_status", "search_all"}, Created: time.Now(), Updated: time.Now()})).To(Succeed())
		got, err := first.GetChat(ctx, "alice", "kid")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.AllowedTools).To(Equal([]string{"get_status", "search_all"}))
		// UpdateChat leaves the list alone.
		got.Title = "later"
		Expect(first.UpdateChat(ctx, got)).To(Succeed())
		got, _ = first.GetChat(ctx, "alice", "kid")
		Expect(got.AllowedTools).To(Equal([]string{"get_status", "search_all"}))
		// The table as it was before the column.
		Expect(db.Exec("ALTER TABLE studio_chats DROP COLUMN allowed_tools").Error).To(Succeed())
		second, err := store.NewGORM(openSQLite(path))
		Expect(err).NotTo(HaveOccurred())
		got, err = second.GetChat(ctx, "alice", "kid")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.AllowedTools).To(BeEmpty())
	})

	It("reads the single connection stored before sets as a set of one, and writes the list", func() {
		db := openSQLite(filepath.Join(GinkgoT().TempDir(), "studio.db"))
		s, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		Expect(s.CreateChat(context.Background(), session.ChatRecord{ID: "old", Principal: "alice", Title: "Old", Created: time.Now(), Updated: time.Now()})).To(Succeed())
		// The column as the earlier version wrote it: one binding ID per add-on.
		Expect(db.Exec(`UPDATE studio_chats SET connections = ? WHERE id = ?`, `{"tracker":"b1"}`, "old").Error).To(Succeed())
		got, err := s.GetChat(context.Background(), "alice", "old")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Connections).To(Equal(connsets.Sets{"tracker": {"b1"}}))
		Expect(s.SetConnections(context.Background(), "alice", "old", got.Connections)).To(Succeed())
		var raw string
		Expect(db.Raw(`SELECT connections FROM studio_chats WHERE id = ?`, "old").Scan(&raw).Error).To(Succeed())
		Expect(raw).To(Equal(`{"tracker":["b1"]}`))
	})

	// A second handle on the same database sees what the first wrote.
	It("survives a reopen", func() {
		path := filepath.Join(GinkgoT().TempDir(), "studio.db")
		open := func() store.Store {
			s, err := store.NewGORM(openSQLite(path))
			Expect(err).NotTo(HaveOccurred())
			return s
		}
		storetest.Seed(open())
		storetest.CheckSeed(open())
	})

	// The beat of a turn and the cutoff of the reaper come from the database
	// clock, so the reap does not depend on the clock of the calling machine.
	It("measures how long a turn is idle on the database clock", func() {
		ctx := context.Background()
		db := openSQLite(filepath.Join(GinkgoT().TempDir(), "studio.db"))
		s, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		now := time.Now().UTC()
		Expect(s.CreateChat(ctx, session.ChatRecord{ID: "a", Principal: "alice", Created: now, Updated: now})).To(Succeed())
		Expect(s.ClaimTurn(ctx, "alice", "a", "r1")).To(Succeed())
		Expect(db.Exec("UPDATE studio_chats SET run_beat = ? WHERE id = ?", now.Add(-10*time.Minute), "a").Error).To(Succeed())
		Expect(s.ReapTurns(ctx, 15*time.Minute)).To(BeEmpty(), "a turn idle for 10 minutes was reaped at 15")
		Expect(s.TouchTurn(ctx, "alice", "a", "r1")).To(Succeed())
		Expect(db.Exec("UPDATE studio_chats SET run_beat = ? WHERE id = ?", now.Add(-10*time.Minute), "a").Error).To(Succeed())
		Expect(s.ReapTurns(ctx, 5*time.Minute)).To(HaveLen(1))
	})

	// ReapTurns frees the chat and restores its messages in one transaction: when
	// the restore fails the chat must stay claimed, or the lost messages could
	// never be given back.
	It("reaps turns atomically", func() {
		ctx := context.Background()
		db := openSQLite(filepath.Join(GinkgoT().TempDir(), "studio.db"))
		s, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		now := time.Now().UTC()
		Expect(s.CreateChat(ctx, session.ChatRecord{ID: "a", Principal: "alice", Created: now, Updated: now})).To(Succeed())
		Expect(s.AddPending(ctx, "alice", "a", "m")).Error().NotTo(HaveOccurred())
		Expect(s.ClaimTurn(ctx, "alice", "a", "r1")).To(Succeed())
		Expect(s.TakePending(ctx, "alice", "a")).Error().NotTo(HaveOccurred())
		Expect(db.Exec(`CREATE TRIGGER no_restore BEFORE UPDATE ON studio_pending
		BEGIN SELECT RAISE(ABORT, 'forced'); END`).Error).NotTo(HaveOccurred())
		Expect(s.ReapTurns(ctx, -time.Hour)).Error().To(HaveOccurred(), "ReapTurns should fail when the restore fails")
		info, err := s.Turn(ctx, "alice", "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Running).To(BeTrue(), "turn after failed reap = %+v; want still running", info)
	})

	// A database made before goals existed: AutoMigrate adds the columns and
	// fills the old rows, so their chats read with no goal and take one.
	It("migrates a table made before goals", func() {
		ctx := context.Background()
		db := openSQLite(filepath.Join(GinkgoT().TempDir(), "studio.db"))
		_, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Exec(`ALTER TABLE studio_chats DROP COLUMN goal`).Error).NotTo(HaveOccurred())
		Expect(db.Exec(`ALTER TABLE studio_chats DROP COLUMN goal_rev`).Error).NotTo(HaveOccurred())
		Expect(db.Exec(`INSERT INTO studio_chats (id, principal, title) VALUES ('old', 'alice', 'Old chat')`).Error).NotTo(HaveOccurred())
		s, err := store.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		rec, err := s.GetChat(ctx, "alice", "old")
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Goal).To(BeNil())
		Expect(s.UpdateGoal(ctx, "alice", "old", func(*session.Goal) (*session.Goal, error) {
			return &session.Goal{Text: "g", State: session.GoalActive}, nil
		})).To(Succeed())
		rec, err = s.GetChat(ctx, "alice", "old")
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Goal.Text).To(Equal("g"))
	})
})

var _ = Describe("the chat list of the GORM store without the blobs", func() {
	ctx := context.Background()
	var st store.Store
	BeforeEach(func() {
		var err error
		st, err = store.NewGORM(openSQLite(filepath.Join(GinkgoT().TempDir(), "studio.db")))
		Expect(err).NotTo(HaveOccurred())
	})

	It("lists the same chats and leaves out the harness state", func() {
		now := time.Now().UTC().Truncate(time.Second)
		for i, id := range []string{"c1", "c2", "c3"} {
			Expect(st.CreateChat(ctx, session.ChatRecord{
				ID: id, Principal: "alice", Title: "chat " + id, Kind: session.KindChat, Model: "m",
				Origin: session.OriginAddon, OriginID: "dlg", Created: now, Updated: now.Add(time.Duration(i) * time.Minute),
				HarnessState: []byte("a very large harness state"),
			})).To(Succeed())
		}
		lister, ok := st.(store.SlimChatLister)
		Expect(ok).To(BeTrue(), "the GORM store lists without the blobs")

		full, err := st.ListChats(ctx, "alice", session.ChatCursor{}, 10)
		Expect(err).NotTo(HaveOccurred())
		slim, err := lister.ListChatsSlim(ctx, "alice", session.ChatCursor{}, 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(slim).To(HaveLen(3))
		for i := range full {
			Expect(full[i].HarnessState).NotTo(BeEmpty())
			Expect(slim[i].HarnessState).To(BeEmpty())
			full[i].HarnessState = slim[i].HarnessState
			Expect(slim[i]).To(Equal(full[i]), "only the blobs differ")
		}
		// The paging still works.
		page, err := lister.ListChatsSlim(ctx, "alice", session.ChatCursor{Updated: slim[0].Updated, ID: slim[0].ID}, 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(page).To(HaveLen(2))
	})
	It("reads the turn of a chat from the columns of the turn only", func() {
		now := time.Now().UTC()
		Expect(st.CreateChat(ctx, session.ChatRecord{ID: "c1", Principal: "alice", Kind: session.KindChat, Created: now, Updated: now,
			HarnessState: []byte("state")})).To(Succeed())
		info, err := st.Turn(ctx, "alice", "c1")
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Running).To(BeFalse())
		_, err = st.Turn(ctx, "bob", "c1")
		Expect(err).To(MatchError(session.ErrNotFound))
	})
})
