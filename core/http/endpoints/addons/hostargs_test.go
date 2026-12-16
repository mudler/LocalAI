// SPDX-License-Identifier: MIT
package addons

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// recordingRuntime keeps the arguments of each read that reached the add-on.
type recordingRuntime struct {
	contract.Runtime
	got *[]string
}

func (r recordingRuntime) Read(_ context.Context, e contract.Envelope) (contract.Result, error) {
	*r.got = append(*r.got, string(e.Request.Arguments))
	return contract.Result{Payload: []byte(`{}`)}, nil
}

type recordingOwner struct{ client recordingRuntime }

func (o recordingOwner) Runtime(context.Context, string) (addonruntime.Instance, error) {
	return addonruntime.Instance{Generation: 1, Incarnation: "current", Client: o.client}, nil
}

// statusOnly declares one read tool that names no resource.
type statusOnly struct{}

func (statusOnly) DeclaredTools(context.Context, string, uint64) ([]string, error) {
	return []string{"status"}, nil
}

func (statusOnly) DeclaredCapabilities(context.Context, string, uint64) (contract.Capabilities, error) {
	return contract.Capabilities{Tools: []string{"status"}, ToolDefinitions: []contract.ToolDefinition{
		{Name: "status", Kind: contract.ToolKindRead, InputSchema: []byte(`{"type":"object","properties":{}}`)}}}, nil
}

var _ = Describe("arguments that only the host may send", func() {
	var (
		got []string
		g   *gateway.Gateway
		e   *echo.Echo
	)
	owner := contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: "local-owner"}
	BeforeEach(func() {
		got = nil
		store, err := policy.OpenStore(filepath.Join(GinkgoT().TempDir(), "policy"), policy.ModeLocalOwner)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = store.Close() })
		revalidate := auth.AddonRevalidate(nil, auth.AddonModeLocalOwner)
		p := policy.New(store, policy.Options{Revalidate: revalidate, CreateAuthority: func(context.Context, contract.Actor, string) error { return nil }})
		key, err := p.Register(context.Background(), owner, "sample")
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Commit(context.Background(), owner, key)).To(Succeed())
		provider := p.Gateway()
		g = &gateway.Gateway{Runtime: recordingOwner{recordingRuntime{got: &got}}, Revalidate: revalidate, Admission: provider, Resolver: provider, Tools: statusOnly{}}
		e = echo.New()
		e.Use(auth.Middleware(nil, &config.ApplicationConfig{}))
		opt := WithOwnership(auth.AddonModeLocalOwner)
		e.POST("/api/addons/dispatch", Dispatch(g, nil, opt))
		e.POST("/api/addons/relay", Relay(g, nil, opt))
	})
	post := func(path, body string) int {
		r := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w.Code
	}
	request := func(args string) string {
		return `{"addonId":"sample","operationId":"op","generation":1,"action":"read","arguments":` + args + `}`
	}

	It("are refused by dispatch and relay, which pages and scripts use", func() {
		for _, args := range []string{`{"tool":"status","hostImageErrors":true}`, `{"tool":"status","HOSTIMAGEERRORS":false}`} {
			Expect(post("/api/addons/dispatch", request(args))).To(Equal(http.StatusBadRequest), args)
			Expect(post("/api/addons/relay", `{"kind":"json","request":`+request(args)+`}`)).To(Equal(http.StatusBadRequest), args)
		}
		Expect(got).To(BeEmpty())
		Expect(post("/api/addons/dispatch", request(`{"tool":"status"}`))).To(Equal(http.StatusOK))
		Expect(post("/api/addons/relay", `{"kind":"json","request":`+request(`{"tool":"status"}`)+`}`)).To(Equal(http.StatusOK))
		Expect(got).To(HaveLen(2))
	})

	It("pass the owner's gateway when the host sends them", func() {
		args := `{"tool":"status","hostImageErrors":true}`
		_, err := g.Dispatch(context.Background(), owner, contract.Request{AddonID: "sample", OperationID: "op", Generation: 1, Action: "read", Arguments: []byte(args)})
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal([]string{args}))
	})
})
