package p2pagent_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2pagent"
)

var _ = Describe("the agent chat protocol", func() {
	var (
		ctx    context.Context
		cancel context.CancelFunc
		store  p2pagent.Store
		srv    *p2pagent.Server
		paired map[string]bool
		pmu    sync.Mutex
		share  p2pagent.Share
		// dial serves the stream in process, as the peer named by from.
		from string
	)
	dial := func(_ context.Context, _ string) (net.Conn, error) {
		c, s := net.Pipe()
		go srv.ServeConn(ctx, s, from)
		return c, nil
	}

	BeforeEach(func() {
		ctx, cancel = context.WithCancel(context.Background())
		DeferCleanup(cancel)
		store, _ = p2pagent.NewStore("")
		pmu.Lock()
		paired = map[string]bool{"friend": true, "other": true}
		pmu.Unlock()
		from = "friend"
		var err error
		share, err = store.Put(ctx, p2pagent.Share{AgentID: "a1", OwnerID: "u1", Name: "Writer", Description: "writes", Peers: []string{"friend"}})
		Expect(err).NotTo(HaveOccurred())
		srv = &p2pagent.Server{
			Store: store,
			Paired: func(p string) bool {
				pmu.Lock()
				defer pmu.Unlock()
				return paired[p]
			},
			Runner: func(ctx context.Context, s p2pagent.Share, body []byte, w p2pagent.ResponseWriter) error {
				w.WriteHeader(http.StatusOK)
				for _, chunk := range []string{"data: one\n\n", "data: two\n\n", "data: [DONE]\n\n"} {
					if _, err := w.Write([]byte(chunk)); err != nil {
						return err
					}
				}
				return nil
			},
		}
	})

	It("lists only the shares open to the peer, without the agent or the owner", func() {
		_, err := store.Put(ctx, p2pagent.Share{AgentID: "a2", OwnerID: "u1", Name: "Everyone"})
		Expect(err).NotTo(HaveOccurred())
		_, err = store.Put(ctx, p2pagent.Share{AgentID: "a3", OwnerID: "u1", Name: "Private", Peers: []string{"other"}})
		Expect(err).NotTo(HaveOccurred())

		infos, err := p2pagent.List(ctx, dial, "owner")
		Expect(err).NotTo(HaveOccurred())
		Expect(infos).To(HaveLen(2))
		Expect(infos[0].Name).To(Equal("Everyone"))
		Expect(infos[1]).To(Equal(p2pagent.Info{ID: share.ID, Name: "Writer", Description: "writes"}))
	})

	It("refuses a peer that is not paired", func() {
		from = "stranger"
		_, err := p2pagent.List(ctx, dial, "owner")
		var se *p2pagent.StatusError
		Expect(errors.As(err, &se)).To(BeTrue())
		Expect(se.Status).To(Equal(http.StatusForbidden))

		_, err = p2pagent.Chat(ctx, dial, "owner", share.ID, []byte(`{"messages":[]}`))
		Expect(errors.As(err, &se)).To(BeTrue())
		Expect(se.Status).To(Equal(http.StatusForbidden))
	})

	It("refuses a paired peer a share does not name, as if it did not exist", func() {
		from = "other"
		_, err := p2pagent.Chat(ctx, dial, "owner", share.ID, []byte(`{"messages":[]}`))
		var se *p2pagent.StatusError
		Expect(errors.As(err, &se)).To(BeTrue())
		Expect(se.Status).To(Equal(http.StatusNotFound))

		_, err = p2pagent.Chat(ctx, dial, "owner", "nope", []byte(`{"messages":[]}`))
		Expect(errors.As(err, &se)).To(BeTrue())
		Expect(se.Status).To(Equal(http.StatusNotFound))
	})

	It("streams the answer of the agent", func() {
		body, err := p2pagent.Chat(ctx, dial, "owner", share.ID, []byte(`{"messages":[{"role":"user","content":"hi"}]}`))
		Expect(err).NotTo(HaveOccurred())
		defer body.Close()
		got, err := io.ReadAll(body)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(got)).To(Equal("data: one\n\ndata: two\n\ndata: [DONE]\n\n"))
	})

	It("hands the share and the request body to the runner", func() {
		var gotShare p2pagent.Share
		var gotBody []byte
		srv.Runner = func(_ context.Context, s p2pagent.Share, body []byte, w p2pagent.ResponseWriter) error {
			gotShare, gotBody = s, body
			_, err := w.Write([]byte("ok"))
			return err
		}
		body, err := p2pagent.Chat(ctx, dial, "owner", share.ID, []byte(`{"a":1}`))
		Expect(err).NotTo(HaveOccurred())
		_, _ = io.ReadAll(body)
		Expect(gotShare.AgentID).To(Equal("a1"))
		Expect(string(gotBody)).To(Equal(`{"a":1}`))
	})

	It("passes on the refusal of the runner", func() {
		srv.Runner = func(_ context.Context, _ p2pagent.Share, _ []byte, w p2pagent.ResponseWriter) error {
			w.Fail(http.StatusTooManyRequests, "slow down")
			return nil
		}
		_, err := p2pagent.Chat(ctx, dial, "owner", share.ID, []byte(`{}`))
		var se *p2pagent.StatusError
		Expect(errors.As(err, &se)).To(BeTrue())
		Expect(se.Status).To(Equal(http.StatusTooManyRequests))
		Expect(se.Error()).To(Equal("slow down"))
	})

	Describe("revocation", func() {
		// slow starts a chat that sends one chunk and then waits for its context.
		slow := func() (io.ReadCloser, chan struct{}) {
			running, ended := make(chan struct{}), make(chan struct{})
			srv.Runner = func(ctx context.Context, _ p2pagent.Share, _ []byte, w p2pagent.ResponseWriter) error {
				defer close(ended)
				close(running)
				_, _ = w.Write([]byte("data: first\n\n"))
				<-ctx.Done()
				return ctx.Err()
			}
			body, err := p2pagent.Chat(ctx, dial, "owner", share.ID, []byte(`{}`))
			Expect(err).NotTo(HaveOccurred())
			Eventually(running).Should(BeClosed())
			return body, ended
		}

		It("ends a running chat when the share is revoked, and refuses a new one", func() {
			body, ended := slow()
			defer body.Close()
			Expect(store.Delete(ctx, share.ID)).To(Succeed())
			srv.Revoke(share.ID)
			Eventually(ended).Should(BeClosed())
			_, err := io.ReadAll(body)
			Expect(err).To(Or(BeNil(), HaveOccurred()))

			_, err = p2pagent.Chat(ctx, dial, "owner", share.ID, []byte(`{}`))
			var se *p2pagent.StatusError
			Expect(errors.As(err, &se)).To(BeTrue())
			Expect(se.Status).To(Equal(http.StatusNotFound))
		})

		It("ends the chats of a peer that is not paired any more", func() {
			body, ended := slow()
			defer body.Close()
			pmu.Lock()
			paired["friend"] = false
			pmu.Unlock()
			srv.Recheck(ctx)
			Eventually(ended).Should(BeClosed())

			_, err := p2pagent.List(ctx, dial, "owner")
			var se *p2pagent.StatusError
			Expect(errors.As(err, &se)).To(BeTrue())
			Expect(se.Status).To(Equal(http.StatusForbidden))
		})

		It("ends a chat when its share no longer names the peer", func() {
			body, ended := slow()
			defer body.Close()
			_, err := store.Put(ctx, p2pagent.Share{AgentID: "a1", OwnerID: "u1", Name: "Writer", Peers: []string{"other"}})
			Expect(err).NotTo(HaveOccurred())
			srv.Recheck(ctx)
			Eventually(ended).Should(BeClosed())
		})

		It("ends the chat on the owner when the caller hangs up", func() {
			body, ended := slow()
			Expect(body.Close()).To(Succeed())
			Eventually(ended, 5*time.Second).Should(BeClosed())
		})
	})
})
