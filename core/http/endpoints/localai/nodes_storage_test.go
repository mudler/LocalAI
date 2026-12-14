// SPDX-License-Identifier: MIT
package localai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

type storageWorker struct{ reply workerctl.ReclaimRunReply }

func (*storageWorker) ReclaimStatus(_ context.Context, _ string, req workerctl.ReclaimStatusRequest, _ time.Duration) (*workerctl.ReclaimStatusReply, error) {
	return &workerctl.ReclaimStatusReply{OverrideRevision: req.Override.Revision}, nil
}

func (w *storageWorker) ReclaimRun(context.Context, string, workerctl.ReclaimRunRequest, time.Duration) (*workerctl.ReclaimRunReply, error) {
	return &w.reply, nil
}

var _ = Describe("The storage reclaim of a backend node over HTTP", func() {
	var (
		registry *nodes.NodeRegistry
		worker   *storageWorker
		opt      RegisterOption
		id       string
	)

	BeforeEach(func() {
		var err error
		registry, err = nodes.NewNodeRegistry(testutil.SetupTestDB())
		Expect(err).ToNot(HaveOccurred())
		node := &nodes.BackendNode{Name: "w1", NodeType: nodes.NodeTypeBackend, Address: "127.0.0.1:50051", ReclaimProtocol: 1}
		Expect(registry.Register(context.Background(), node, true)).To(Succeed())
		id = node.ID
		worker = &storageWorker{}
		opt = WithNodeStorage(&nodes.WorkerStorage{Registry: registry, Control: worker})
	})

	send := func(handler echo.HandlerFunc, method, body string) *httptest.ResponseRecorder {
		GinkgoHelper()
		req := httptest.NewRequest(method, "/", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.SetParamNames("id")
		c.SetParamValues(id)
		Expect(handler(c)).To(Succeed())
		return rec
	}
	put := func(body string) int {
		GinkgoHelper()
		return send(SetNodeStorageSettingsEndpoint(opt), http.MethodPut, body).Code
	}
	override := func() workerctl.ReclaimOverride {
		GinkgoHelper()
		node, err := registry.Get(context.Background(), id)
		Expect(err).ToNot(HaveOccurred())
		return *nodes.ReclaimOverrideOf(node)
	}

	It("merges the fields of a PUT into the override, and clears one field with null", func() {
		Expect(put(`{"models":{"enabled":false}}`)).To(Equal(http.StatusOK))
		Expect(put(`{"models":{"max_size":"5GB"}}`)).To(Equal(http.StatusOK))
		m := override().Models
		Expect(m.Enabled).ToNot(BeNil())
		Expect(*m.Enabled).To(BeFalse())
		Expect(*m.MaxSize).To(Equal("5GB"))

		Expect(put(`{"models":{"max_size":null},"staging":null}`)).To(Equal(http.StatusOK))
		m = override().Models
		Expect(*m.Enabled).To(BeFalse())
		Expect(m.MaxSize).To(BeNil())
		Expect(override().Staging).To(BeNil())

		Expect(put(`{"models":{"enabled":null}}`)).To(Equal(http.StatusOK))
		Expect(override().Models).To(BeNil())
	})

	DescribeTable("refuses a body that would be read as a clear",
		func(body string) {
			Expect(put(`{"models":{"enabled":false}}`)).To(Equal(http.StatusOK))
			Expect(put(body)).To(Equal(http.StatusBadRequest))
			Expect(override().Revision).To(Equal(int64(1)))
			Expect(*override().Models.Enabled).To(BeFalse())
		},
		Entry("an unknown field of a category", `{"models":{"enable":true}}`),
		Entry("a field in the wrong case", `{"models":{"Enabled":true}}`),
		Entry("an unknown category", `{"model":{"enabled":true}}`),
		Entry("a field outside its category", `{"models":{"ttl":"1h"},"enabled":true}`),
		Entry("an empty category", `{"models":{}}`),
		Entry("an empty body object", `{}`),
		Entry("a wrong type", `{"models":{"enabled":"false"}}`),
		Entry("a second value after the body", `{"models":{"ttl":"1h"}}{}`),
	)

	It("names the block of a real run instead of a storage limit", func() {
		worker.reply = workerctl.ReclaimRunReply{Reason: workerctl.BlockedShared, Message: "another worker uses it",
			Limit: &workerctl.ReclaimLimitError{Category: "models", LimitKind: "min_free", Limit: 1}}
		rec := send(RunNodeStorageEndpoint(opt), http.MethodPost, `{"category":"models","dry_run":false}`)
		Expect(rec.Code).To(Equal(http.StatusConflict))
		Expect(rec.Body.String()).To(And(ContainSubstring("storage_reclaim_blocked"),
			ContainSubstring("shared_directory"), ContainSubstring("another worker uses it")))
		var body StorageBlocked
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body.Error.Type).To(Equal("storage_reclaim_blocked"))
		Expect(body.Error.Reason).To(Equal(workerctl.BlockedShared))
		Expect(body.Error.Message).To(ContainSubstring("nothing was deleted"))
	})

	It("passes on why the worker keeps each protected item, and invents nothing for an older worker", func() {
		worker.reply = workerctl.ReclaimRunReply{Plan: &reclaim.PlanView{DryRun: true, Protected: []reclaim.ItemView{
			{ID: "new-worker", ProtectedReason: workerctl.ProtectedPinned},
		}}}
		rec := send(RunNodeStorageEndpoint(opt), http.MethodPost, `{"category":"models"}`)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"protected_reason":"pinned"`))

		// What a worker of the version before sends: no protected_reason.
		var old workerctl.ReclaimRunReply
		Expect(json.Unmarshal([]byte(`{"plan":{"dry_run":true,"protected":[{"id":"old-worker","size_bytes":1}],"protected_total":1}}`), &old)).To(Succeed())
		worker.reply = old
		rec = send(RunNodeStorageEndpoint(opt), http.MethodPost, `{"category":"models"}`)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"id":"old-worker"`))
		Expect(rec.Body.String()).ToNot(ContainSubstring("protected_reason"))
	})

	It("takes the reclaim protocol of every heartbeat, also none", func() {
		a := &nodes.BackendNode{Name: "w2", NodeType: nodes.NodeTypeBackend, Address: "127.0.0.1:50052", ReclaimProtocol: 1}
		Expect(registry.Register(context.Background(), a, true)).To(Succeed())
		Expect(registry.HasOlderWorkers(context.Background(), a.ID)).To(BeFalse())
		Expect(send(HeartbeatEndpoint(registry), http.MethodPost, `{"available_disk":5}`).Code).To(Equal(http.StatusOK))
		Expect(registry.HasOlderWorkers(context.Background(), a.ID)).To(BeTrue())
		Expect(send(HeartbeatEndpoint(registry), http.MethodPost, `{"reclaim_protocol":1}`).Code).To(Equal(http.StatusOK))
		Expect(registry.HasOlderWorkers(context.Background(), a.ID)).To(BeFalse())
	})
})
