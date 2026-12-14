package inproc

import (
	"context"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/hosthistory"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	localaitools "github.com/mudler/LocalAI/core/services/localaitools"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

var _ = Describe("get_worker_history on a single machine", func() {
	ctx := context.Background()

	It("says that nothing is stored when the server keeps no history", func() {
		out, err := (&Client{}).GetWorkerHistory(ctx, localaitools.WorkerHistoryQuery{Days: 7})
		Expect(err).ToNot(HaveOccurred())
		Expect(out.Stored).To(BeFalse())
		Expect(out.Days).To(BeEmpty())
	})

	It("refuses a node id, which only a cluster has", func() {
		_, err := (&Client{}).GetWorkerHistory(ctx, localaitools.WorkerHistoryQuery{NodeID: "n1"})
		Expect(err).To(MatchError(ContainSubstring("distributed mode only")))
	})

	It("reads the stored days of this machine and lists only the days with data", func() {
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "history.db"), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		store, err := hosthistory.NewStore(ctx, db)
		Expect(err).ToNot(HaveOccurred())
		hub := hosttelemetry.New()
		hub.Record(hosttelemetry.LocalID, "m", hosttelemetry.Sample{CompletionTokens: 42, GenDuration: time.Millisecond})
		hosthistory.NewRecorder(hosthistory.RecorderOptions{Hub: hub, Store: store}).Close()
		service := hosthistory.NewService(hub, store, nil)
		client := &Client{WorkerHistory: func() *hosthistory.Service { return service }}

		out, err := client.GetWorkerHistory(ctx, localaitools.WorkerHistoryQuery{Days: 7})
		Expect(err).ToNot(HaveOccurred())
		Expect(out.Stored).To(BeTrue())
		Expect(out.Days).To(HaveLen(1))
		Expect(out.Last7Days.Tokens).To(Equal(new(42.0)))
		Expect(out.Workers).To(BeEmpty())
	})
})
