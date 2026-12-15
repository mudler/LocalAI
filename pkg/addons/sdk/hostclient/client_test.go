// SPDX-License-Identifier: MIT
package hostclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func startupFor(endpoint string) protocol.Startup {
	return protocol.Startup{HostEndpoint: endpoint, HostCredential: "secret", Limits: contract.DefaultLimits()}
}

var _ = Describe("host client", func() {
	It("sends the credential and the body", func() {
		var gotCred string
		var gotReq contract.HostRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCred = r.Header.Get("X-Addon-Host-Credential")
			_ = json.NewDecoder(r.Body).Decode(&gotReq)
			_ = json.NewEncoder(w).Encode(contract.HostResponse{Result: json.RawMessage(`{"id":"j1"}`)})
		}))
		DeferCleanup(srv.Close)
		c := New(startupFor(srv.URL))
		Expect(c).NotTo(BeNil(), "no client for a loopback endpoint")
		var out struct{ ID string }
		Expect(c.Do(context.Background(), "op1", "finetune.get", map[string]string{"jobId": "j1"}, &out)).To(Succeed())
		Expect(gotCred).To(Equal("secret"))
		Expect(gotReq.OperationID).To(Equal("op1"))
		Expect(gotReq.Op).To(Equal("finetune.get"))
		Expect(string(gotReq.Arguments)).To(Equal(`{"jobId":"j1"}`))
		Expect(out.ID).To(Equal("j1"))
	})

	It("turns an error answer into a host error", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(contract.HostResponse{Error: &contract.HostError{Code: "scope", Message: "no"}})
		}))
		DeferCleanup(srv.Close)
		err := New(startupFor(srv.URL)).Do(context.Background(), "op1", "finetune.start", nil, nil)
		var he *contract.HostError
		Expect(errors.As(err, &he)).To(BeTrue(), "got %v", err)
		Expect(he.Code).To(Equal("scope"))
	})

	It("gives a nil client for a startup without an endpoint", func() {
		c := New(protocol.Startup{})
		Expect(c).To(BeNil())
		Expect(c.Do(context.Background(), "op1", "finetune.get", nil, nil)).To(MatchError(ErrNoHostOps))
	})

	DescribeTable("gives a nil client for a non-loopback endpoint",
		func(endpoint string) {
			Expect(New(startupFor(endpoint))).To(BeNil())
		},
		Entry(nil, "http://10.0.0.1:80"),
		Entry(nil, "http://example.com:80"),
		Entry(nil, "https://127.0.0.1:80"),
		Entry(nil, "http://127.0.0.1"),
		Entry(nil, "http://127.0.0.1:80/x"),
		Entry(nil, "http://localhost:80"),
		Entry(nil, "http://127.0.0.1:0"),
		Entry(nil, "http://user@127.0.0.1:80"),
		Entry(nil, "http://[::1]:80"),
	)
})

var _ = Describe("the typed calls of the delegated agents", func() {
	var (
		got []contract.HostRequest
		c   *Client
	)
	BeforeEach(func() {
		got = nil
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req contract.HostRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			got = append(got, req)
			result := `{"delegation":"dlg_aaaaaaaaaaaaaaaaaaaa","run":"r1","agent":"Writer","status":"done","reply":"ok"}`
			if req.Op == contract.DelegationGetOp {
				result = `{"delegation":"dlg_aaaaaaaaaaaaaaaaaaaa","agents":[{"id":"a1","name":"Researcher"},{"id":"a2","name":"Writer"}]}`
			}
			_ = json.NewEncoder(w).Encode(contract.HostResponse{Result: json.RawMessage(result)})
		}))
		DeferCleanup(srv.Close)
		c = New(startupFor(srv.URL))
	})

	It("reads the agents and runs the one named", func() {
		ctx := context.Background()
		v, err := Delegation(ctx, c, "live-1")
		Expect(err).NotTo(HaveOccurred())
		Expect(v.ListsAgents()).To(BeTrue())
		Expect(v.Agents).To(HaveLen(2))

		run, err := RunAgent(ctx, c, "bg1", contract.AgentRunRequest{Delegation: v.Delegation, AgentID: v.Agents[1].ID, Input: "x"})
		Expect(err).NotTo(HaveOccurred())
		Expect(run.Agent).To(Equal("Writer"))
		run, err = AgentResult(ctx, c, "bg2", contract.AgentResultRequest{Delegation: v.Delegation, Run: run.Run})
		Expect(err).NotTo(HaveOccurred())
		Expect(run.Status).To(Equal(contract.AgentRunDone))

		Expect(got).To(HaveLen(3))
		Expect([]string{got[0].Op, got[1].Op, got[2].Op}).To(Equal([]string{contract.DelegationGetOp, contract.AgentRunOp, contract.AgentResultOp}))
		Expect(got[0].OperationID).To(Equal("live-1"))
		Expect(string(got[0].Arguments)).To(Equal(`{}`))
		Expect(string(got[1].Arguments)).To(MatchJSON(`{"delegation":"dlg_aaaaaaaaaaaaaaaaaaaa","agentId":"a2","input":"x"}`))
	})

	It("says there are no host operations on a client the host did not give", func() {
		var none *Client
		_, err := Delegation(context.Background(), none, "live-1")
		Expect(err).To(MatchError(ErrNoHostOps))
	})
})

var _ = Describe("resource registration helpers", func() {
	It("send the key and the ID on the two operations and read the results", func() {
		var got []contract.HostRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req contract.HostRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			got = append(got, req)
			body := `{"resourceId":"r0123456789abcdef0123456789abcdef","created":true}`
			if req.Op == contract.ResourceReleaseOp {
				body = `{"released":true}`
			}
			_ = json.NewEncoder(w).Encode(contract.HostResponse{Result: json.RawMessage(body)})
		}))
		DeferCleanup(srv.Close)
		c := New(startupFor(srv.URL))
		id, created, err := RegisterResource(context.Background(), c, "live-1", "notebook-1")
		Expect(err).NotTo(HaveOccurred())
		Expect(id).To(Equal("r0123456789abcdef0123456789abcdef"))
		Expect(created).To(BeTrue())
		ok, err := ReleaseResource(context.Background(), c, "live-1", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(got).To(HaveLen(2))
		Expect(got[0].Op).To(Equal("resources.register"))
		Expect(string(got[0].Arguments)).To(Equal(`{"key":"notebook-1"}`))
		Expect(got[1].Op).To(Equal("resources.release"))
		Expect(string(got[1].Arguments)).To(Equal(`{"resourceId":"` + id + `"}`))
	})
})
