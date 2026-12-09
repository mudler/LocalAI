// SPDX-License-Identifier: MIT
package gateway

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"net/http"
	"sync"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type logSink struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *logSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *logSink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// A person types a key on a page of an add-on. It travels in the arguments of
// the dispatched call, through a frontend, to the owner. No log of the
// frontend may record the arguments, on any outcome.
var _ = Describe("what a frontend logs about a dispatched add-on call", func() {
	const key = "fake-key-7d41c0"
	actor := contract.Actor{UserID: "u", CredentialID: "key:k", Mode: "named-user"}
	request := contract.Request{OperationID: "op-key", AddonID: "fixture-distro", Action: "act",
		Arguments: []byte(`{"key":"` + key + `"}`)}

	var logs *logSink
	BeforeEach(func() {
		logs = &logSink{}
		xlog.SetLogger(xlog.NewLoggerWithHandler(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}), xlog.LogLevel("debug")))
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		log.SetOutput(logs)
		DeferCleanup(func() {
			xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("info"), "text"))
			slog.SetDefault(previous)
			log.SetOutput(GinkgoWriter)
		})
	})

	// The owner here is another handler of the same process, so what it logs
	// would show too: these handlers log nothing.
	run := func(owner func(*Carrier) http.Handler) {
		_, cs := carrierFixture(owner)
		_, _ = cs["front-a"].Dispatch(context.Background(), actor, request)
		_, _ = cs["front-a"].Act(context.Background(), actor, request)
		Expect(logs.String()).NotTo(ContainSubstring(key))
	}

	It("records no argument when the owner refuses the call", func() {
		run(func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(&Gateway{Revalidate: func(context.Context, contract.Actor) error { return ErrForbidden }})
			Expect(e).NotTo(HaveOccurred())
			return h
		})
	})

	It("records no argument when the owner fails the call", func() {
		run(func(*Carrier) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/addons/audience" {
					_, _ = w.Write([]byte(`{"audience":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}`))
					return
				}
				http.Error(w, "broken", http.StatusInternalServerError)
			})
		})
	})

	It("records no argument when the reply is lost", func() {
		run(func(*Carrier) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/addons/audience" {
					_, _ = w.Write([]byte(`{"audience":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}`))
					return
				}
				conn, _, e := w.(http.Hijacker).Hijack()
				Expect(e).NotTo(HaveOccurred())
				_ = conn.Close()
			})
		})
	})
})
