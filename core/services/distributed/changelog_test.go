package distributed_test

import (
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/testutil"
)

// changeLogContract is what the change log does on every database. Two stores
// on one database are two frontends of a cluster.
func changeLogContract(open func() *gorm.DB) {
	var a, b *distributed.ChangeLogStore

	BeforeEach(func() {
		db := open()
		var err error
		a, err = distributed.NewChangeLogStore(db)
		Expect(err).NotTo(HaveOccurred())
		b, err = distributed.NewChangeLogStore(db)
		Expect(err).NotTo(HaveOccurred())
	})

	add := func(job string) {
		GinkgoHelper()
		Expect(a.Add(distributed.ChangeRecord{ID: "id-" + job, JobID: job, Kind: "model", Action: "install", Element: "gallery@" + job, Name: job,
			State: distributed.ChangeRunning, Source: "person", UserID: "u1"})).To(Succeed())
	}
	ended := func(job string, at time.Time, inRun bool) {
		GinkgoHelper()
		Expect(a.Add(distributed.ChangeRecord{ID: "id-" + job, JobID: job, Kind: "model", Action: "install", Name: job,
			State: distributed.ChangeCompleted, InRun: inRun, StartedAt: at, FinishedAt: &at})).To(Succeed())
	}
	finished := func() []distributed.ChangeRecord {
		GinkgoHelper()
		recs, err := b.Finished()
		Expect(err).NotTo(HaveOccurred())
		return recs
	}
	names := func() []string {
		GinkgoHelper()
		var out []string
		for _, r := range finished() {
			out = append(out, r.Name)
		}
		return out
	}

	It("shows a finished change with its person and versions to the other frontend", func() {
		add("one")
		Expect(finished()).To(BeEmpty())
		Expect(a.SetVersions("one", "1.0", "")).To(Succeed())
		Expect(a.Finish("one", distributed.ChangeEnd{State: distributed.ChangeCompleted, To: "2.0"})).To(Succeed())
		recs := finished()
		Expect(recs).To(HaveLen(1))
		Expect(recs[0].UserID).To(Equal("u1"))
		Expect(recs[0].From).To(Equal("1.0"))
		Expect(recs[0].To).To(Equal("2.0"))
		Expect(recs[0].FinishedAt).NotTo(BeNil())
		// The first end counts.
		Expect(b.Finish("one", distributed.ChangeEnd{State: distributed.ChangeFailed})).To(Succeed())
		Expect(finished()[0].State).To(Equal(distributed.ChangeCompleted))
	})

	It("keeps one record for a job that is added twice", func() {
		add("one")
		add("one")
		Expect(a.Finish("one", distributed.ChangeEnd{State: distributed.ChangeCompleted})).To(Succeed())
		Expect(finished()).To(HaveLen(1))
	})

	It("resumes a paused install once, under a new job and with its request", func() {
		add("one")
		// The frontend that took the click does not know the request; the one
		// that runs the install fills it in.
		Expect(b.Pause("one", distributed.ChangePause{})).To(Succeed())
		_, err := b.Resume("one", "nope")
		Expect(err).To(MatchError(distributed.ErrChangeNotPaused))
		Expect(a.Pause("one", distributed.ChangePause{Progress: 42, CurrentBytes: 42, TotalBytes: 100, Request: "element: x"})).To(Succeed())
		paused, err := b.Paused()
		Expect(err).NotTo(HaveOccurred())
		Expect(paused).To(HaveLen(1))
		Expect(paused[0].Progress).To(BeEquivalentTo(42))

		rec, err := b.Resume("one", "two")
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Request).To(Equal("element: x"))
		_, err = a.Resume("one", "three")
		Expect(err).To(MatchError(distributed.ErrChangeNotPaused))
		Expect(b.Finish("two", distributed.ChangeEnd{State: distributed.ChangeCompleted})).To(Succeed())
		recs := finished()
		Expect(recs).To(HaveLen(1))
		Expect(recs[0].WasPaused).To(BeTrue())
		Expect(recs[0].UserID).To(Equal("u1"))
	})

	It("drops a paused install, by job or because its model is asked for again", func() {
		for _, job := range []string{"one", "two", "three"} {
			add(job)
			Expect(a.Pause(job, distributed.ChangePause{Request: "r"})).To(Succeed())
		}
		Expect(b.Drop("one")).To(Succeed())
		Expect(b.Drop("one")).To(MatchError(distributed.ErrChangeNotPaused))
		Expect(b.DropPausedOf("model", "two")).To(Succeed())
		Expect(names()).To(ConsistOf("one", "two"))
		paused, err := a.Paused()
		Expect(err).NotTo(HaveOccurred())
		Expect(paused).To(HaveLen(1))
	})

	It("ends the changes of a frontend that is gone, and takes a late end over the guess", func() {
		add("one")
		add("paused")
		Expect(a.Pause("paused", distributed.ChangePause{Request: "r"})).To(Succeed())
		n, err := b.Interrupt(time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(BeZero())
		n, err = b.Interrupt(0)
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(BeEquivalentTo(1))
		Expect(finished()[0].ErrorKey).To(Equal(distributed.ChangeKeyInterrupted))
		Expect(a.Finish("one", distributed.ChangeEnd{State: distributed.ChangeCompleted})).To(Succeed())
		Expect(finished()[0].State).To(Equal(distributed.ChangeCompleted))
		Expect(finished()[0].ErrorKey).To(BeEmpty())
	})

	It("prunes by age and by count, and counts the changes of upgrade runs on their own", func() {
		now := time.Now()
		add("running")
		ended("old", now.Add(-48*time.Hour), false)
		ended("a", now.Add(-3*time.Minute), false)
		ended("b", now.Add(-2*time.Minute), false)
		ended("run", now.Add(-4*time.Minute), true)
		n, err := b.Prune(24*time.Hour, 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(BeEquivalentTo(2))
		Expect(names()).To(Equal([]string{"b", "run"}))
		n, err = b.Prune(0, -1)
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(BeZero())
		Expect(a.Finish("running", distributed.ChangeEnd{State: distributed.ChangeCompleted})).To(Succeed())
		Expect(names()).To(ContainElement("running"))
	})

	It("clears what is over and leaves what runs or waits", func() {
		add("running")
		add("paused")
		Expect(a.Pause("paused", distributed.ChangePause{Request: "r"})).To(Succeed())
		ended("a", time.Now(), false)
		Expect(b.ClearFinished()).To(Succeed())
		Expect(finished()).To(BeEmpty())
		empty, err := a.Empty()
		Expect(err).NotTo(HaveOccurred())
		Expect(empty).To(BeFalse())
	})
}

var _ = Describe("ChangeLogStore on SQLite", func() {
	changeLogContract(openUpgradeRunSQLite)
})

var _ = Describe("ChangeLogStore on PostgreSQL", Label("postgres"), func() {
	url := os.Getenv("LOCALAI_TEST_POSTGRES_URL")
	BeforeEach(func() {
		if url == "" {
			Skip("set LOCALAI_TEST_POSTGRES_URL to run the change log against PostgreSQL")
		}
	})
	changeLogContract(func() *gorm.DB { return testutil.OpenPostgresSchema(url, "change_log") })
})
