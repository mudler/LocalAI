package hosthistory_test

import (
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/services/hosthistory"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

func openSQLite(path string) *gorm.DB {
	db, err := sqlitedb.Open(path, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	Expect(err).ToNot(HaveOccurred())
	return db
}

func closeDB(db *gorm.DB) {
	raw, err := db.DB()
	Expect(err).ToNot(HaveOccurred())
	Expect(raw.Close()).To(Succeed())
}

// clock is a settable time shared by the hubs, recorders and readers of a spec.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

var midnight = time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)

func specs(open func() *gorm.DB) {
	var (
		ctx   = context.Background()
		c     *clock
		hub   *hosttelemetry.Hub
		db    *gorm.DB
		store *hosthistory.Store
		rec   *hosthistory.Recorder
		read  *hosthistory.Service
		keep  [2]int
	)
	noon := midnight.Add(12 * time.Hour)
	newRecorder := func(h *hosttelemetry.Hub, s *hosthistory.Store) *hosthistory.Recorder {
		return hosthistory.NewRecorder(hosthistory.RecorderOptions{
			Hub: h, Store: s, Now: c.now,
			Retention: func() (int, int) { return keep[0], keep[1] },
		})
	}
	BeforeEach(func() {
		// Ten seconds in, so that a request of one second starts and ends in
		// the same interval.
		c = &clock{t: noon.Add(10 * time.Second)}
		keep = [2]int{7, 90}
		hub = hosttelemetry.NewWithClock(c.now)
		db = open()
		var err error
		store, err = hosthistory.NewStore(ctx, db)
		Expect(err).ToNot(HaveOccurred())
		rec = newRecorder(hub, store)
		read = hosthistory.NewService(hub, store, c.now)
	})

	// serve makes one request of tokens in one second, finishing now.
	serve := func(h *hosttelemetry.Hub, id string, tokens int) {
		h.Record(id, "m", hosttelemetry.Sample{CompletionTokens: tokens, GenDuration: time.Second, TTFT: 100 * time.Millisecond})
	}
	todayOf := func(s *hosthistory.Service, id string) hosthistory.Day {
		d, err := s.Daily(ctx, id, 7)
		Expect(err).ToNot(HaveOccurred())
		Expect(d.Days).To(HaveLen(7))
		return d.Days[6]
	}

	It("writes only closed intervals, and the open one at shutdown", func() {
		serve(hub, "n", 50)
		Expect(rec.Flush(ctx, false)).To(Succeed())
		rows, err := store.IntervalRows(ctx, "n", noon, noon.Add(time.Hour))
		Expect(err).ToNot(HaveOccurred())
		Expect(rows).To(BeEmpty())
		Expect(rec.Flush(ctx, true)).To(Succeed())
		rows, err = store.IntervalRows(ctx, "n", noon, noon.Add(time.Hour))
		Expect(err).ToNot(HaveOccurred())
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].Stats.Tokens).To(BeNumerically("~", 50, 1e-6))
		Expect(rows[0].Stats.Rate.Count()).To(Equal(uint64(1)))
	})

	It("replaces a row when late data adds to it and never adds twice", func() {
		hub.Tick("n", nil)
		c.t = noon.Add(6 * time.Minute)
		Expect(rec.Flush(ctx, false)).To(Succeed())
		// A request that ran over both intervals ends now.
		hub.Record("n", "m", hosttelemetry.Sample{CompletionTokens: 600, GenDuration: 6 * time.Minute})
		c.t = noon.Add(11 * time.Minute)
		Expect(rec.Flush(ctx, false)).To(Succeed())
		Expect(rec.Flush(ctx, false)).To(Succeed())
		rows, err := store.IntervalRows(ctx, "n", noon, noon.Add(time.Hour))
		Expect(err).ToNot(HaveOccurred())
		var total float64
		for _, r := range rows {
			total += r.Stats.Tokens
		}
		Expect(total).To(BeNumerically("~", 600, 1e-6))
		Expect(*todayOf(read, "n").Summary.Tokens).To(Equal(600.0))
	})

	It("does not double count with two frontends, and a poorer one overwrites nothing", func() {
		other := hosttelemetry.NewWithClock(c.now)
		otherRec := newRecorder(other, store)
		// Both frontends apply the same observations; one started late and
		// missed the first.
		hub.Tick("n", new(10.0))
		serve(hub, "n", 40)
		for _, h := range []*hosttelemetry.Hub{hub, other} {
			h.Tick("n", new(10.0))
			serve(h, "n", 60)
		}
		c.t = noon.Add(6 * time.Minute)
		Expect(rec.Flush(ctx, false)).To(Succeed())
		Expect(otherRec.Flush(ctx, false)).To(Succeed())
		rows, err := store.IntervalRows(ctx, "n", noon, noon.Add(time.Hour))
		Expect(err).ToNot(HaveOccurred())
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].Stats.Tokens).To(BeNumerically("~", 100, 1e-6))
		Expect(*todayOf(hosthistory.NewService(other, store, c.now), "n").Summary.Tokens).To(Equal(100.0))
	})

	It("takes percentiles from the merged histograms of several rows", func() {
		for range 19 {
			serve(hub, "n", 100)
		}
		c.t = noon.Add(7 * time.Minute)
		serve(hub, "n", 5)
		c.t = noon.Add(20 * time.Minute)
		Expect(rec.Flush(ctx, false)).To(Succeed())
		// A new process: the answer can only come from the rows.
		h, err := hosthistory.NewService(hosttelemetry.NewWithClock(c.now), store, c.now).History(ctx, "n", 6*time.Hour)
		Expect(err).ToNot(HaveOccurred())
		Expect(h.Stored).To(BeTrue())
		Expect(h.WindowSeconds).To(Equal(6 * 3600))
		Expect(h.IntervalSeconds).To(Equal(300))
		Expect(h.Points).To(HaveLen(2))
		Expect(h.Summary.Requests).To(Equal(int64(20)))
		// Nearest rank 5% of 20 requests is the slowest one.
		Expect(*h.Summary.RateP5TokensPerSecond).To(BeNumerically("~", 5, 0.5))
		Expect(*h.Summary.Tokens).To(Equal(1905.0))
	})

	It("steps long windows coarser and keeps gaps out", func() {
		hub.Tick("n", nil)
		c.t = noon.Add(6 * time.Minute)
		Expect(rec.Flush(ctx, false)).To(Succeed())
		c.t = noon.Add(3 * time.Hour)
		hub.Tick("n", nil)
		for window, step := range map[time.Duration]int{24 * time.Hour: 900, 7 * 24 * time.Hour: 3600} {
			h, err := read.History(ctx, "n", window)
			Expect(err).ToNot(HaveOccurred())
			Expect(h.IntervalSeconds).To(Equal(step))
			for _, p := range h.Points {
				Expect(p.TokensPerSecond).To(Equal(new(0.0)))
			}
			// Two moments three hours apart: two points, and nothing in
			// the time between them.
			Expect(h.Points).To(HaveLen(2))
		}
	})

	It("keeps live rates independent of stored history and the requested range", func() {
		s := hub.StartLive("n", "m")
		s.Observe(100, false)
		c.t = c.t.Add(10 * time.Second)
		s.Finish(100)
		for _, window := range []time.Duration{time.Hour, 24 * time.Hour} {
			h, err := read.History(ctx, "n", window)
			Expect(err).NotTo(HaveOccurred())
			Expect(h.Live).To(HaveLen(60))
			Expect(h.Live[59].OutputTPS).To(HaveValue(Equal(10.0)))
			Expect(h.Summary.Requests).To(BeZero())
		}
		serve(hub, "n", 100)
		c.t = c.t.Add(time.Minute)
		h, err := read.History(ctx, "n", time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(h.Summary.Requests).To(Equal(int64(1)))
		Expect(h.Summary.Tokens).To(HaveValue(Equal(100.0)))
	})

	It("answers the last hour from memory with a summary", func() {
		hub.Tick("n", nil)
		serve(hub, "n", 30)
		c.t = noon.Add(time.Minute)
		h, err := read.History(ctx, "n", time.Hour)
		Expect(err).ToNot(HaveOccurred())
		Expect(h.IntervalSeconds).To(Equal(30))
		Expect(h.Points).ToNot(BeEmpty())
		Expect(*h.Summary.Tokens).To(Equal(30.0))
	})

	It("degrades to the last hour without a store", func() {
		hub.Tick("n", nil)
		c.t = noon.Add(time.Minute)
		bare := hosthistory.NewService(hub, nil, c.now)
		h, err := bare.History(ctx, "n", 7*24*time.Hour)
		Expect(err).ToNot(HaveOccurred())
		Expect(h.Stored).To(BeFalse())
		Expect(h.WindowSeconds).To(Equal(3600))
		Expect(h.IntervalSeconds).To(Equal(30))
		d, err := bare.Daily(ctx, "n", 30)
		Expect(err).ToNot(HaveOccurred())
		Expect(d.Stored).To(BeFalse())
		Expect(d.Days).To(BeEmpty())
	})

	It("rolls days up in UTC, marks partial days and leaves empty days as gaps", func() {
		c.t = midnight.Add(-30 * time.Second)
		serve(hub, "n", 10)
		c.t = midnight.Add(30 * time.Second)
		serve(hub, "n", 20)
		c.t = midnight.Add(10 * time.Minute)
		Expect(rec.Flush(ctx, false)).To(Succeed())
		d, err := hosthistory.NewService(hosttelemetry.NewWithClock(c.now), store, c.now).Daily(ctx, "n", 7)
		Expect(err).ToNot(HaveOccurred())
		yesterday, today := d.Days[5], d.Days[6]
		Expect(yesterday.Date).To(Equal("2026-03-09"))
		Expect(today.Date).To(Equal("2026-03-10"))
		Expect(*yesterday.Summary.Tokens).To(Equal(10.0))
		Expect(*today.Summary.Tokens).To(Equal(20.0))
		Expect(yesterday.Partial).To(BeTrue(), "it was observed for seconds only")
		Expect(today.Partial).To(BeTrue(), "today is still running")
		Expect(d.Days[4].Summary).To(BeNil())
		Expect(d.Days[4].Partial).To(BeFalse())
	})

	It("compares the last seven days with the seven before", func() {
		days := hosthistory.NewService(hub, store, c.now)
		for _, back := range []int{10, 9, 2} {
			c.t = noon.AddDate(0, 0, -back).Add(10 * time.Second)
			serve(hub, "n", back*100)
			Expect(rec.Flush(ctx, true)).To(Succeed())
		}
		c.t = noon
		d, err := days.Daily(ctx, "n", 7)
		Expect(err).ToNot(HaveOccurred())
		Expect(*d.Last7.Summary.Tokens).To(Equal(200.0))
		Expect(d.Last7.DaysWithData).To(Equal(1))
		Expect(*d.Previous7.Summary.Tokens).To(Equal(1900.0))
		Expect(d.Previous7.DaysWithData).To(Equal(2))
	})

	It("adds up the workers of a cluster, also one that is gone", func() {
		serve(hub, "a", 100)
		serve(hub, "gone", 7)
		c.t = noon.Add(6 * time.Minute)
		Expect(rec.Flush(ctx, false)).To(Succeed())
		got, err := read.Cluster(ctx, []hosthistory.Worker{{ID: "a", Name: "alpha"}, {ID: "idle", Name: "never seen"}}, 7)
		Expect(err).ToNot(HaveOccurred())
		Expect(*got.Days[6].Summary.Tokens).To(Equal(107.0))
		Expect(got.Days[6].Workers).To(Equal(2))
		Expect(got.Workers).To(HaveLen(3))
		Expect(got.Workers[0].ID).To(Equal("a"))
		Expect(got.Workers[1].Removed).To(BeTrue())
		Expect(got.Workers[2].Summary).To(BeNil())
	})

	It("removes rows past their retention", func() {
		for _, back := range []int{100, 20, 1} {
			c.t = noon.AddDate(0, 0, -back).Add(10 * time.Second)
			serve(hub, "n", 1)
			Expect(rec.Flush(ctx, true)).To(Succeed())
		}
		c.t = noon
		Expect(rec.Prune(ctx)).To(Succeed())
		intervals, err := store.IntervalRows(ctx, "n", noon.AddDate(-1, 0, 0), noon)
		Expect(err).ToNot(HaveOccurred())
		Expect(intervals).To(HaveLen(1))
		days, err := store.DayRows(ctx, "n", noon.AddDate(-1, 0, 0), noon)
		Expect(err).ToNot(HaveOccurred())
		Expect(days).To(HaveLen(2))
		keep = [2]int{7, 10}
		Expect(rec.Prune(ctx)).To(Succeed())
		days, err = store.DayRows(ctx, "n", noon.AddDate(-1, 0, 0), noon)
		Expect(err).ToNot(HaveOccurred())
		Expect(days).To(HaveLen(1))
	})

	It("keeps serving requests when the database fails, and catches up", func() {
		hub.Tick("n", nil)
		c.t = noon.Add(6 * time.Minute)
		Expect(db.Exec("ALTER TABLE worker_history_intervals RENAME TO broken").Error).To(Succeed())
		Expect(rec.Flush(ctx, false)).ToNot(Succeed())
		rec.Tick(ctx) // logs, does not panic or block
		serve(hub, "n", 5)
		Expect(hub.Telemetry("n")).ToNot(BeNil())
		Expect(db.Exec("ALTER TABLE broken RENAME TO worker_history_intervals").Error).To(Succeed())
		c.t = noon.Add(11 * time.Minute)
		Expect(rec.Flush(ctx, false)).To(Succeed())
		rows, err := store.IntervalRows(ctx, "n", noon, noon.Add(time.Hour))
		Expect(err).ToNot(HaveOccurred())
		Expect(rows).To(HaveLen(2))
	})

	It("writes nothing while another frontend holds the lead", func() {
		follower := hosthistory.NewRecorder(hosthistory.RecorderOptions{
			Hub: hub, Store: store, Now: c.now,
			Retention: func() (int, int) { return 7, 90 },
			Lead:      func(context.Context) bool { return false },
		})
		hub.Tick("n", nil)
		c.t = noon.Add(6 * time.Minute)
		follower.Tick(ctx)
		follower.Close()
		rows, err := store.IntervalRows(ctx, "n", noon, noon.Add(time.Hour))
		Expect(err).ToNot(HaveOccurred())
		Expect(rows).To(BeEmpty())
	})
}

var _ = Describe("History in SQLite", func() {
	specs(func() *gorm.DB {
		db := openSQLite(filepath.Join(GinkgoT().TempDir(), "history.db"))
		DeferCleanup(func() { closeDB(db) })
		return db
	})

	It("survives a restart", func() {
		ctx := context.Background()
		path := filepath.Join(GinkgoT().TempDir(), "history.db")
		c := &clock{t: midnight.Add(time.Hour)}
		run := func() (*gorm.DB, *hosttelemetry.Hub, *hosthistory.Store) {
			db := openSQLite(path)
			store, err := hosthistory.NewStore(ctx, db)
			Expect(err).ToNot(HaveOccurred())
			return db, hosttelemetry.NewWithClock(c.now), store
		}
		db, hub, store := run()
		hub.Record("n", "m", hosttelemetry.Sample{CompletionTokens: 9, GenDuration: time.Second})
		hosthistory.NewRecorder(hosthistory.RecorderOptions{Hub: hub, Store: store, Now: c.now}).Close()
		closeDB(db)
		db, hub, store = run()
		DeferCleanup(func() { closeDB(db) })
		d, err := hosthistory.NewService(hub, store, c.now).Daily(ctx, "n", 7)
		Expect(err).ToNot(HaveOccurred())
		Expect(*d.Days[6].Summary.Tokens).To(Equal(9.0))
	})
})

var _ = Describe("History in PostgreSQL", func() {
	specs(func() *gorm.DB {
		url := os.Getenv("LOCALAI_TEST_POSTGRES_URL")
		if url == "" {
			Skip("set LOCALAI_TEST_POSTGRES_URL to run the history specs against PostgreSQL")
		}
		return testutil.OpenPostgresSchema(url, "history")
	})
})

var _ = DescribeTable("ParseWindow",
	func(in string, want time.Duration, ok bool) {
		got, err := hosthistory.ParseWindow(in)
		if !ok {
			Expect(err).To(HaveOccurred())
			return
		}
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(want))
	},
	Entry("empty", "", time.Hour, true),
	Entry("minutes", "15m", 15*time.Minute, true),
	Entry("a day", "24h", 24*time.Hour, true),
	Entry("days", "7d", 7*24*time.Hour, true),
	Entry("clamped", "400d", 7*24*time.Hour, true),
	Entry("clamped hours", "1000h", 7*24*time.Hour, true),
	Entry("zero", "0s", time.Duration(0), false),
	Entry("negative days", "-1d", time.Duration(0), false),
	Entry("nonsense", "week", time.Duration(0), false),
)
