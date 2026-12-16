package mcpconns_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a connector that is down", func() {
	var (
		hits atomic.Int64
		e    *env
		id   string
	)
	BeforeEach(func() {
		hits.Store(0)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		DeferCleanup(srv.Close)
		e = newEnv()
		c, err := e.svc.Create(specCtx(), "alice", httpInput("Docs", srv.URL))
		Expect(err).NotTo(HaveOccurred())
		id = c.ID
	})
	resolve := func() int64 {
		GinkgoHelper()
		before := hits.Load()
		tools, missing := e.svc.Resolve(specCtx(), "alice", []string{id}, false)
		Expect(tools).To(BeEmpty())
		Expect(missing).To(Equal([]string{"MCP connector Docs (cannot be reached)"}))
		return hits.Load() - before
	}

	It("is tried again at once, then less and less often", func() {
		Expect(resolve()).To(BeNumerically(">", 0))
		Expect(resolve()).To(BeNumerically(">", 0))
		Expect(resolve()).To(BeZero(), "the next lookup does not wait for it")
		e.advance(6 * time.Second)
		Expect(resolve()).To(BeNumerically(">", 0))
		Expect(resolve()).To(BeZero())
	})

	It("is tried at once after its record changed", func() {
		resolve()
		resolve()
		Expect(resolve()).To(BeZero())
		e.advance(time.Millisecond)
		c, err := e.store.Get(specCtx(), id)
		Expect(err).NotTo(HaveOccurred())
		c.Updated = c.Updated.Add(time.Second)
		Expect(e.store.Put(specCtx(), c)).To(Succeed())
		Expect(resolve()).To(BeNumerically(">", 0))
	})
})
