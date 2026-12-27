// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"fmt"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakeBackends struct{ fakeJobs }

func (f *fakeBackends) ListBackends(context.Context) (BackendList, error) {
	return BackendList{Backends: []BackendEntry{{Name: "llama-cpp", Installed: true, Version: "1", Available: "2"}}}, f.err
}
func (f *fakeBackends) InstallBackend(_ context.Context, _, name string) (string, error) {
	return f.start("install " + name)
}
func (f *fakeBackends) UpgradeBackend(_ context.Context, addonID, name string) (string, error) {
	return f.start("upgrade " + addonID + " " + name)
}

var _ = Describe("Backend operations of the instance", func() {
	ops := []string{OpBackendsList, OpBackendsInstall, OpBackendsUpgrade, OpBackendsStatus}
	var (
		host *fakeBackends
		r    *instanceRig
	)
	BeforeEach(func() {
		host = &fakeBackends{}
		r = newInstanceRig(func(r *instanceRig) error { return RegisterBackends(r.f.b, host, r.audit, NewInstanceJobs()) }, ops...)
	})

	It("lists backends", func() {
		status, body := r.call(OpBackendsList, `{}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(MatchJSON(`{"result":{"installDisabled":false,"backends":[{"name":"llama-cpp","installed":true,"version":"1","available":"2"}]}}`))
	})

	DescribeTable("queues a job and records it",
		func(op, started string) {
			status, body := r.call(op, `{"name":"llama-cpp"}`)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(body).To(MatchJSON(`{"result":{"jobId":"job1"}}`))
			Expect(host.started).To(Equal([]string{started}))
			Expect(r.audited).To(Equal([]string{
				op + " " + instanceAddon + " llama-cpp requested",
				op + " " + instanceAddon + " llama-cpp done",
			}))
			status, body = r.call(OpBackendsStatus, `{"jobId":"job1"}`)
			Expect(status).To(Equal(http.StatusOK), body)
		},
		Entry("an install", OpBackendsInstall, "install llama-cpp"),
		Entry("an upgrade", OpBackendsUpgrade, "upgrade "+instanceAddon+" llama-cpp"),
	)

	It("keeps an upgrade apart from an install of the same name", func() {
		r.call(OpBackendsInstall, `{"name":"llama-cpp"}`)
		_, body := r.call(OpBackendsUpgrade, `{"name":"llama-cpp"}`)
		Expect(body).To(ContainSubstring("job2"))
	})

	DescribeTable("takes a gallery name and nothing else",
		func(op, args string) {
			status, body := r.call(op, args)
			Expect(status).To(Equal(http.StatusBadRequest), body)
			Expect(host.started).To(BeEmpty())
		},
		Entry("an image", OpBackendsInstall, `{"name":"oci://registry.example/b:latest"}`),
		Entry("a path", OpBackendsInstall, `{"name":"/tmp/backend"}`),
		Entry("a uri field", OpBackendsInstall, `{"name":"llama-cpp","uri":"x"}`),
		Entry("an id field", OpBackendsInstall, `{"id":"llama-cpp"}`),
		Entry("a path to upgrade", OpBackendsUpgrade, `{"name":"a/b"}`),
		Entry("an unknown field of the list", OpBackendsList, `{"galleries":[]}`),
	)

	DescribeTable("changes nothing for the candidate of an upgrade",
		func(op string) {
			r.candidate(ops...)
			status, body := r.call(op, `{"name":"llama-cpp"}`)
			Expect(status).To(Equal(http.StatusConflict), body)
			Expect(body).To(ContainSubstring("not_committed"))
			Expect(host.started).To(BeEmpty())
		},
		Entry("install", OpBackendsInstall),
		Entry("upgrade", OpBackendsUpgrade),
	)

	It("shares the bound on unfinished jobs", func() {
		for i := range instanceJobsRunning {
			status, body := r.call(OpBackendsInstall, fmt.Sprintf(`{"name":"b%d"}`, i))
			Expect(status).To(Equal(http.StatusOK), body)
		}
		status, body := r.call(OpBackendsUpgrade, `{"name":"b9"}`)
		Expect(status).To(Equal(http.StatusConflict), body)
		Expect(body).To(ContainSubstring("too many installs"))
	})
})
