package workerregistry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A frontend gives the data plane token to a node that is approved. To a node
// that waits it answers worker_token_held, with a value under worker_token
// that is not the token. The worker asks again until it has the token, and
// its caller starts no server before AwaitWorkerToken returns.
var _ = Describe("The data plane token of a worker that waits for approval", func() {
	var (
		calls   atomic.Int32
		heldFor int32
		srv     *httptest.Server
		c       *RegistrationClient
	)
	register := func(ctx context.Context) (*RegisterResponse, error) {
		return c.RegisterFull(ctx, map[string]any{"name": "w"})
	}

	BeforeEach(func() {
		calls.Store(0)
		heldFor = 0
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			answer := map[string]any{"id": "n1", "status": "healthy", "worker_token": "data-token"}
			if n <= heldFor {
				answer = map[string]any{"id": "n1", "status": "pending", "worker_token": "not-the-token", "worker_token_held": true}
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(answer)
		}))
		DeferCleanup(srv.Close)
		c = &RegistrationClient{FrontendURL: srv.URL, JoinToken: "ljt_x.y"}
	})

	wait := WorkerTokenWait{First: time.Millisecond, Max: 5 * time.Millisecond}

	It("never takes the value of a held answer for the token", func() {
		heldFor = 1
		_, err := register(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(c.WorkerTokenHeld()).To(BeTrue())
		Expect(c.WorkerToken()).To(BeEmpty())
	})

	It("registers again until the frontend gives the token", func() {
		heldFor = 3
		_, err := register(context.Background())
		Expect(err).ToNot(HaveOccurred())
		token, err := c.AwaitWorkerToken(context.Background(), register, "", wait)
		Expect(err).ToNot(HaveOccurred())
		Expect(token).To(Equal("data-token"))
		Expect(c.WorkerTokenHeld()).To(BeFalse())
		Expect(calls.Load()).To(Equal(int32(4)))
	})

	It("waits also when the worker could derive a token of its own", func() {
		heldFor = 2
		_, err := register(context.Background())
		Expect(err).ToNot(HaveOccurred())
		token, err := c.AwaitWorkerToken(context.Background(), register, "derived-here", wait)
		Expect(err).ToNot(HaveOccurred())
		Expect(token).To(Equal("data-token"))
	})

	It("keeps waiting through a frontend that does not answer", func() {
		heldFor = 1
		_, err := register(context.Background())
		Expect(err).ToNot(HaveOccurred())
		failures := 2
		flaky := func(ctx context.Context) (*RegisterResponse, error) {
			if failures > 0 {
				failures--
				return nil, context.DeadlineExceeded
			}
			return register(ctx)
		}
		token, err := c.AwaitWorkerToken(context.Background(), flaky, "", wait)
		Expect(err).ToNot(HaveOccurred())
		Expect(token).To(Equal("data-token"))
	})

	It("stops when the worker is told to stop, with no token", func() {
		heldFor = 1 << 30
		_, err := register(context.Background())
		Expect(err).ToNot(HaveOccurred())
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		token, err := c.AwaitWorkerToken(ctx, register, "derived-here", wait)
		Expect(err).To(MatchError(context.DeadlineExceeded))
		Expect(token).To(BeEmpty())
	})

	It("returns at once the token of a frontend that gives it, without another registration", func() {
		_, err := register(context.Background())
		Expect(err).ToNot(HaveOccurred())
		token, err := c.AwaitWorkerToken(context.Background(), register, "derived-here", wait)
		Expect(err).ToNot(HaveOccurred())
		Expect(token).To(Equal("data-token"))
		Expect(calls.Load()).To(Equal(int32(1)))
	})

	It("returns the derived token when the frontend names none, as before", func() {
		c = &RegistrationClient{FrontendURL: srv.URL}
		token, err := c.AwaitWorkerToken(context.Background(), register, "derived-here", wait)
		Expect(err).ToNot(HaveOccurred())
		Expect(token).To(Equal("derived-here"))
		Expect(calls.Load()).To(BeZero())
	})
})
