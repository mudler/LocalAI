package mcpconns_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
)

// flakyServer is an MCP server whose open sessions can be broken while it
// keeps accepting new ones.
type flakyServer struct {
	*httptest.Server
	inits, slowCalls atomic.Int32
	mu               sync.Mutex
	seen             map[string]bool
	// gone answers 404, as a restarted server does. hung accepts
	// notifications but never answers a request.
	gone, hung map[string]bool
}

func newFlakyServer() *flakyServer {
	f := &flakyServer{seen: map[string]bool{}, gone: map[string]bool{}, hung: map[string]bool{}}
	srv := mcp.NewServer(&mcp.Implementation{Name: "flaky", Version: "1"}, nil)
	addEcho(srv, "echo")
	mcp.AddTool(srv, &mcp.Tool{Name: "slow", Description: "never answers in time"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ echoIn) (*mcp.CallToolResult, any, error) {
		f.slowCalls.Add(1)
		select {
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
		}
		return &mcp.CallToolResult{}, nil, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	stop := make(chan struct{})
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("Mcp-Session-Id")
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		request := bytes.Contains(body, []byte(`"id":`))
		f.mu.Lock()
		if id == "" {
			f.inits.Add(1)
		} else {
			f.seen[id] = true
		}
		gone, hung := f.gone[id], f.hung[id]
		f.mu.Unlock()
		switch {
		case gone:
			http.Error(w, "session not found", http.StatusNotFound)
		case hung && request:
			select {
			case <-r.Context().Done():
			case <-stop:
			}
		default:
			h.ServeHTTP(w, r)
		}
	}))
	DeferCleanup(func() { close(stop); f.CloseClientConnections(); f.Close() })
	return f
}

// breakSessions marks the sessions open now in m.
func (f *flakyServer) breakSessions(m map[string]bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id := range f.seen {
		m[id] = true
	}
}

func toolsByName(e *env, id string) map[string]mcpconns.Tool {
	tools, missing := e.svc.Resolve(specCtx(), "u1", []string{id}, false)
	Expect(missing).To(BeEmpty())
	out := map[string]mcpconns.Tool{}
	for _, t := range tools {
		out[t.Name] = t
	}
	return out
}

var hi = json.RawMessage(`{"text":"hi"}`)

var _ = Describe("Connector sessions", func() {
	setup := func() (*env, *flakyServer, mcpconns.Connector) {
		e := newEnv()
		f := newFlakyServer()
		c, err := e.svc.Create(specCtx(), "u1", httpInput("Docs", f.URL))
		Expect(err).NotTo(HaveOccurred())
		return e, f, c
	}

	It("keeps the session when a call times out, without a retry", func() {
		e, f, c := setup()
		one, other := toolsByName(e, c.ID), toolsByName(e, c.ID)

		_, err := one["slow"].Run(specCtx(), hi)
		Expect(err).To(MatchError(ContainSubstring("did not answer within")))

		Expect(one["echo"].Run(specCtx(), hi)).To(Equal("echo: hi"), "a later call of the same turn")
		Expect(other["echo"].Run(specCtx(), hi)).To(Equal("echo: hi"), "another chat that shares the session")
		Expect(f.inits.Load()).To(Equal(int32(1)), "a healthy session was replaced")
		Expect(f.slowCalls.Load()).To(Equal(int32(1)), "the failed call was run again")
	})

	It("keeps the session when the caller cancels a call", func() {
		e, f, c := setup()
		tools := toolsByName(e, c.ID)
		ctx, cancel := context.WithCancel(specCtx())
		go func() {
			defer GinkgoRecover()
			Eventually(f.slowCalls.Load).Should(Equal(int32(1)))
			cancel()
		}()
		_, err := tools["slow"].Run(ctx, hi)
		Expect(err).To(HaveOccurred())

		Expect(tools["echo"].Run(specCtx(), hi)).To(Equal("echo: hi"))
		Expect(f.inits.Load()).To(Equal(int32(1)), "a healthy session was replaced")
	})

	It("reconnects on the next call after the server forgot the session", func() {
		e, f, c := setup()
		tools := toolsByName(e, c.ID)
		Expect(tools["echo"].Run(specCtx(), hi)).To(Equal("echo: hi"))
		f.breakSessions(f.gone)

		_, err := tools["echo"].Run(specCtx(), hi)
		Expect(err).To(HaveOccurred(), "the failed call must not be retried")
		Expect(f.inits.Load()).To(Equal(int32(1)))

		Expect(tools["echo"].Run(specCtx(), hi)).To(Equal("echo: hi"))
		Expect(f.inits.Load()).To(Equal(int32(2)))
	})

	It("replaces a session that stopped answering", func() {
		e, f, c := setup()
		tools := toolsByName(e, c.ID)
		Expect(tools["echo"].Run(specCtx(), hi)).To(Equal("echo: hi"))
		f.breakSessions(f.hung)

		_, err := tools["echo"].Run(specCtx(), hi)
		Expect(err).To(HaveOccurred())

		Expect(tools["echo"].Run(specCtx(), hi)).To(Equal("echo: hi"))
		Expect(f.inits.Load()).To(Equal(int32(2)))
	})

	It("restarts a local command that exited during a call", func() {
		self, err := os.Executable()
		Expect(err).NotTo(HaveOccurred())
		vars := map[string]string{"MCPCONNS_HELPER": "die-on-call"}
		e := newEnv()
		e.admin.Store(true)
		c, err := e.svc.Create(specCtx(), "u1", mcpconns.Input{Name: "Local", Transport: mcpconns.TransportStdio, Command: self, Env: &vars, Enabled: true})
		Expect(err).NotTo(HaveOccurred())
		tools := toolsByName(e, c.ID)

		_, err = tools["crash"].Run(specCtx(), hi)
		Expect(err).To(HaveOccurred())
		Expect(tools["local_echo"].Run(specCtx(), hi)).To(Equal("echo: hi"))
	})

	It("does not reconnect a tool of a connector that was edited, switched off or deleted", func() {
		e, f, c := setup()
		tools := toolsByName(e, c.ID)

		_, err := e.svc.Update(specCtx(), "u1", c.ID, httpInput("Docs", f.URL))
		Expect(err).NotTo(HaveOccurred())
		_, err = tools["echo"].Run(specCtx(), hi)
		Expect(err).To(MatchError(ContainSubstring("changed")))

		tools = toolsByName(e, c.ID)
		_, err = e.svc.SetEnabled(specCtx(), "u1", c.ID, false)
		Expect(err).NotTo(HaveOccurred())
		_, err = tools["echo"].Run(specCtx(), hi)
		Expect(err).To(HaveOccurred())

		Expect(e.svc.Delete(specCtx(), "u1", c.ID)).To(Succeed())
		_, err = tools["echo"].Run(specCtx(), hi)
		Expect(err).To(HaveOccurred())
		Expect(e.svc.Sessions()).To(BeZero())
		// One for each lookup above. No refused call opened a session.
		Expect(f.inits.Load()).To(Equal(int32(2)))
	})
})
