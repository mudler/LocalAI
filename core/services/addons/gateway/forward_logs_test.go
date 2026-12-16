// SPDX-License-Identifier: MIT
package gateway

import (
	"bytes"
	"context"
	"fmt"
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
		previous, previousOut := slog.Default(), log.Writer()
		slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		log.SetOutput(logs)
		DeferCleanup(func() {
			// xlog has no getter, so the previous logger cannot be put back:
			// reset it to the default of the process, as the other specs do.
			xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("info"), "text"))
			slog.SetDefault(previous)
			log.SetOutput(previousOut)
		})
	})

	// run sends the call through the frontend by each door and checks that the
	// key is in no log line and in no error that comes back. The owner here is
	// another handler of the same process, so what it logs would show too:
	// these handlers log nothing. wantError says the call must come back as an
	// error, so the error text is really checked.
	run := func(wantError bool, owner func(*Carrier) http.Handler) {
		_, cs := carrierFixture(owner)
		var errs []error
		_, e := cs["front-a"].Dispatch(context.Background(), actor, request)
		errs = append(errs, e)
		_, e = cs["front-a"].Act(context.Background(), actor, request)
		errs = append(errs, e)
		for _, e := range errs {
			if wantError {
				ExpectWithOffset(1, e).To(HaveOccurred())
			}
			if e != nil {
				ExpectWithOffset(1, e.Error()).NotTo(ContainSubstring(key))
				ExpectWithOffset(1, fmt.Sprintf("%+v %#v", e, e)).NotTo(ContainSubstring(key))
			}
		}
		ExpectWithOffset(1, logs.String()).NotTo(ContainSubstring(key))
	}

	It("records no argument when the owner refuses the call", func() {
		run(true, func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(&Gateway{Revalidate: func(context.Context, contract.Actor) error { return ErrForbidden }})
			Expect(e).NotTo(HaveOccurred())
			return h
		})
	})

	It("records no argument when the owner fails the call", func() {
		run(true, func(*Carrier) http.Handler {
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
		run(true, func(*Carrier) http.Handler {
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
