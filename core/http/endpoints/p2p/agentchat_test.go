package p2p_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/p2pagent"
)

type fakeAgentChat struct {
	shares  []AgentShare
	shared  ShareAgentRequest
	removed string
	err     error
	chatErr error
	chat    [2]string
	body    string
}

func (f *fakeAgentChat) ListAgentShares(context.Context) ([]AgentShare, error) {
	return f.shares, f.err
}
func (f *fakeAgentChat) ShareAgent(_ context.Context, req ShareAgentRequest) (AgentShare, error) {
	f.shared = req
	return AgentShare{ID: "s1", AgentID: req.AgentID, Name: "Writer", Peers: req.Peers}, f.err
}
func (f *fakeAgentChat) UnshareAgent(_ context.Context, id string) error {
	f.removed = id
	return f.err
}
func (f *fakeAgentChat) RemoteAgents(context.Context) ([]RemoteAgent, error) {
	return []RemoteAgent{{ID: "p1:s1", PeerID: "p1", ShareID: "s1", Name: "Writer", Instance: "Home Server", Remote: true}}, f.err
}
func (f *fakeAgentChat) ChatRemoteAgent(_ context.Context, peer, share string, body []byte) (io.ReadCloser, error) {
	f.chat, f.body = [2]string{peer, share}, string(body)
	if f.chatErr != nil {
		return nil, f.chatErr
	}
	return io.NopCloser(strings.NewReader("data: hi\n\ndata: [DONE]\n\n")), nil
}

func run(h echo.HandlerFunc, method, body string, params map[string]string) *httptest.ResponseRecorder {
	e := echo.New()
	req := httptest.NewRequest(method, "/", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	var names, values []string
	for k, v := range params {
		names, values = append(names, k), append(values, v)
	}
	c.SetParamNames(names...)
	c.SetParamValues(values...)
	Expect(h(c)).To(Succeed())
	return rec
}

var _ = Describe("the agent chat handlers", func() {
	var f *fakeAgentChat
	BeforeEach(func() { f = &fakeAgentChat{} })

	It("shares an agent with the peers of the request", func() {
		rec := run(ShareAgentEndpoint(f), http.MethodPost, `{"agent_id":"a1","peers":["p1"]}`, nil)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(f.shared.AgentID).To(Equal("a1"))
		Expect(f.shared.Peers).To(Equal([]string{"p1"}))
		Expect(rec.Body.String()).To(ContainSubstring(`"id":"s1"`))
	})

	It("answers 400 for a peer that is not paired and 404 for an unknown agent", func() {
		f.err = ErrInvalid
		Expect(run(ShareAgentEndpoint(f), http.MethodPost, `{"agent_id":"a1","peers":["x"]}`, nil).Code).To(Equal(http.StatusBadRequest))
		f.err = ErrNotFound
		Expect(run(ShareAgentEndpoint(f), http.MethodPost, `{"agent_id":"nope"}`, nil).Code).To(Equal(http.StatusNotFound))
	})

	It("lists and removes shares", func() {
		f.shares = []AgentShare{{ID: "s1", Name: "Writer"}}
		rec := run(ListAgentSharesEndpoint(f), http.MethodGet, "", nil)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring("Writer"))

		rec = run(UnshareAgentEndpoint(f), http.MethodDelete, "", map[string]string{"id": "s1"})
		Expect(rec.Code).To(Equal(http.StatusNoContent))
		Expect(f.removed).To(Equal("s1"))
		f.err = ErrNotFound
		Expect(run(UnshareAgentEndpoint(f), http.MethodDelete, "", map[string]string{"id": "s9"}).Code).To(Equal(http.StatusNotFound))
	})

	It("lists the remote agents with the name of their instance", func() {
		rec := run(RemoteAgentsEndpoint(f), http.MethodGet, "", nil)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"instance":"Home Server"`))
		Expect(rec.Body.String()).To(ContainSubstring(`"remote":true`))
	})

	It("streams the answer of a remote agent", func() {
		rec := run(RemoteAgentChatEndpoint(f), http.MethodPost, `{"messages":[{"role":"user","content":"hi"}]}`, map[string]string{"peer": "p1", "share": "s1"})
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Header().Get("Content-Type")).To(Equal("text/event-stream"))
		Expect(rec.Body.String()).To(Equal("data: hi\n\ndata: [DONE]\n\n"))
		Expect(f.chat).To(Equal([2]string{"p1", "s1"}))
		Expect(f.body).To(ContainSubstring(`"hi"`))
	})

	It("passes on the refusal of the owner and of the gate", func() {
		f.chatErr = &p2pagent.StatusError{Status: http.StatusNotFound, Message: "no such shared agent"}
		rec := run(RemoteAgentChatEndpoint(f), http.MethodPost, `{}`, map[string]string{"peer": "p1", "share": "s1"})
		Expect(rec.Code).To(Equal(http.StatusNotFound))
		Expect(errorOf(rec)).To(Equal("no such shared agent"))

		f.chatErr = ErrForbidden
		rec = run(RemoteAgentChatEndpoint(f), http.MethodPost, `{}`, map[string]string{"peer": "x", "share": "s1"})
		Expect(rec.Code).To(Equal(http.StatusForbidden))
	})

	It("refuses an empty request", func() {
		Expect(run(RemoteAgentChatEndpoint(f), http.MethodPost, ``, map[string]string{"peer": "p1", "share": "s1"}).Code).To(Equal(http.StatusBadRequest))
	})
})
