// SPDX-License-Identifier: MIT
package tools_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/studio/internal/store"
	"github.com/mudler/LocalAI/addons/studio/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// The runtime behind the real protocol handler: the envelope checks, the read
// route and the owner taken from the authority.
var _ = Describe("studio over the add-on protocol", func() {
	var srv *httptest.Server
	post := func(path string, e contract.Envelope) (int, map[string]any) {
		GinkgoHelper()
		body, err := json.Marshal(e)
		Expect(err).NotTo(HaveOccurred())
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("X-LocalAI-Incarnation", "inc")
		res, err := http.DefaultClient.Do(req)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = res.Body.Close() }()
		var out struct {
			Payload map[string]any `json:"payload"`
		}
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out.Payload
	}
	BeforeEach(func() {
		st, err := store.Open(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = st.Close() })
		startup := protocol.Startup{
			Registration: protocol.Registration{AddonID: "studio", Generation: 1, Incarnation: "inc", Protocol: 1},
			Credential:   "secret", Limits: contract.DefaultLimits(),
		}
		srv = httptest.NewServer(protocol.Handler(startup, tools.New(st)))
		DeferCleanup(srv.Close)
	})

	It("saves an entry on /read and lists it back, for that user only", func() {
		code, out := post("/read", env("ann", map[string]any{"tool": "ui-history-put", "entries": []any{record("p1", 10)}}))
		Expect(code).To(Equal(http.StatusOK))
		Expect(out["saved"]).To(HaveLen(1))
		find := func(user string) []any {
			code, out := post("/read", env(user, map[string]any{"tool": "ui-history-list", "type": "image"}))
			Expect(code).To(Equal(http.StatusOK))
			return out["entries"].([]any)
		}
		Expect(find("ann")).To(HaveLen(1))
		Expect(find("bob")).To(BeEmpty())
	})

	It("has no act route", func() {
		e := env("ann", map[string]any{"tool": "ui-history-clear"})
		e.Request.Action, e.Authority.Scope = "act", "act"
		code, _ := post("/act", e)
		Expect(code).To(Equal(http.StatusNotFound))
	})

	It("needs the credential of the incarnation", func() {
		body, _ := json.Marshal(env("ann", map[string]any{"tool": "ui-history-list", "type": "image"}))
		res, err := http.Post(srv.URL+"/read", "application/json", bytes.NewReader(body))
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = res.Body.Close() }()
		Expect(res.StatusCode).To(Equal(http.StatusUnauthorized))
	})
})
