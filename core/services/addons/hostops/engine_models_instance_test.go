// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeJobs is the job side of a fake instance host.
type fakeJobs struct {
	started []string
	status  map[string]JobStatus
	err     error
}

func (f *fakeJobs) start(what string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.started = append(f.started, what)
	id := fmt.Sprintf("job%d", len(f.started))
	if f.status == nil {
		f.status = map[string]JobStatus{}
	}
	f.status[id] = JobStatus{State: JobRunning, Progress: 10}
	return id, nil
}

func (f *fakeJobs) JobStatus(id string) (JobStatus, bool) {
	s, ok := f.status[id]
	return s, ok
}

type fakeModels struct{ fakeJobs }

func (f *fakeModels) Recommend(context.Context) (ModelRecommendations, error) {
	return ModelRecommendations{Tier: "cpu", Models: []ModelRecommendation{{ID: "small", Fit: "fits"}}}, f.err
}
func (f *fakeModels) InstallModel(_ context.Context, _, id string) (string, error) {
	return f.start(id)
}

var _ = Describe("Model operations of the instance", func() {
	ops := []string{OpModelsRecommend, OpModelsInstall, OpModelsStatus}
	var (
		host *fakeModels
		r    *instanceRig
		jobs *InstanceJobs
	)
	BeforeEach(func() {
		host, jobs = &fakeModels{}, NewInstanceJobs()
		r = newInstanceRig(func(r *instanceRig) error { return RegisterModels(r.f.b, host, r.audit, jobs) }, ops...)
	})
	install := func(id string) (int, string) { return r.call(OpModelsInstall, fmt.Sprintf(`{"id":%q}`, id)) }

	It("recommends models", func() {
		status, body := r.call(OpModelsRecommend, `{}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(ContainSubstring(`"id":"small"`))
	})

	It("queues an install, records it first and answers a job", func() {
		status, body := install("localai@llama-3.2-1b-instruct:q4_k_m")
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(MatchJSON(`{"result":{"jobId":"job1"}}`))
		Expect(r.audited).To(Equal([]string{
			"models.install " + instanceAddon + " localai@llama-3.2-1b-instruct:q4_k_m requested",
			"models.install " + instanceAddon + " localai@llama-3.2-1b-instruct:q4_k_m done",
		}))
	})

	DescribeTable("takes a gallery name and nothing else",
		func(args string) {
			status, body := r.call(OpModelsInstall, args)
			Expect(status).To(Equal(http.StatusBadRequest), body)
			Expect(host.started).To(BeEmpty())
			Expect(r.audited).To(BeEmpty())
		},
		Entry("no name", `{}`),
		Entry("a URL", `{"id":"https://example.invalid/m.yaml"}`),
		Entry("a scheme with no slashes", `{"id":"huggingface:org"}`),
		Entry("an OCI scheme", `{"id":"OCI:thing"}`),
		Entry("a scheme after the gallery", `{"id":"localai@file:x"}`),
		Entry("a path", `{"id":"../models/x"}`),
		Entry("an absolute path", `{"id":"/etc/passwd"}`),
		Entry("a Windows path", `{"id":"c:\\x"}`),
		Entry("dots", `{"id":".."}`),
		Entry("a space", `{"id":"a b"}`),
		Entry("too long", `{"id":"`+strings.Repeat("a", 201)+`"}`),
		Entry("a url field", `{"id":"small","url":"x"}`),
		Entry("overrides", `{"id":"small","overrides":{}}`),
		Entry("a config", `{"id":"small","config_file":"x"}`),
		Entry("a number", `{"id":1}`),
	)

	DescribeTable("answers what the host refused, and records it",
		func(cause error, want int, text, outcome string) {
			host.err = cause
			status, body := install("small")
			Expect(status).To(Equal(want), body)
			Expect(body).To(ContainSubstring(text))
			Expect(body).NotTo(ContainSubstring("/srv"))
			Expect(r.audited).To(Equal([]string{
				"models.install " + instanceAddon + " small requested",
				"models.install " + instanceAddon + " small " + outcome,
			}))
		},
		Entry("an unknown name", ErrNotFound, http.StatusNotFound, "not found", "refused"),
		Entry("a switch of the deployment", Refuse("installs are disabled"), http.StatusConflict, "installs are disabled", "refused"),
		Entry("a failure", errors.New("open /srv/x"), http.StatusServiceUnavailable, "operation unavailable", "failed"),
	)

	It("installs nothing that it cannot record", func() {
		r.auditor = errors.New("disk full")
		status, _ := install("small")
		Expect(status).To(Equal(http.StatusServiceUnavailable))
		Expect(host.started).To(BeEmpty())
	})

	It("changes nothing for the candidate of an upgrade", func() {
		r.candidate(ops...)
		status, body := install("small")
		Expect(status).To(Equal(http.StatusConflict), body)
		Expect(body).To(ContainSubstring("not_committed"))
		Expect(host.started).To(BeEmpty())
		Expect(r.audited).To(BeEmpty())
	})

	It("answers the running job again for the same name", func() {
		install("small")
		status, body := install("small")
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(ContainSubstring("job1"))
		Expect(host.started).To(HaveLen(1))
	})

	It("bounds the unfinished jobs of one add-on", func() {
		for i := range instanceJobsRunning {
			status, body := install(fmt.Sprintf("m%d", i))
			Expect(status).To(Equal(http.StatusOK), body)
		}
		status, _ := install("one-more")
		Expect(status).To(Equal(http.StatusConflict))
		host.status["job1"] = JobStatus{State: JobDone}
		status, _ = install("one-more")
		Expect(status).To(Equal(http.StatusOK))
	})

	It("reports the jobs this add-on started and no other", func() {
		install("small")
		status, body := r.call(OpModelsStatus, `{"jobId":"job1"}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(MatchJSON(`{"result":{"state":"running","progress":10}}`))

		host.status["other"] = JobStatus{State: JobRunning}
		status, _ = r.call(OpModelsStatus, `{"jobId":"other"}`)
		Expect(status).To(Equal(http.StatusNotFound))

		r.f.h = r.f.b.HandlerForRuntime("another", "secret", &liveAuthority{grants: map[string]Reason{OpModelsStatus: ReasonNone}}, 1, "")
		status, _ = r.call(OpModelsStatus, `{"jobId":"job1"}`)
		Expect(status).To(Equal(http.StatusNotFound))
	})

	DescribeTable("keeps paths, addresses and secrets out of a job error",
		func(cause, leaked string) {
			install("small")
			host.status["job1"] = JobStatus{State: JobFailed, Error: "download failed: " + cause}
			status, body := r.call(OpModelsStatus, `{"jobId":"job1"}`)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(body).To(ContainSubstring("download failed"))
			Expect(body).NotTo(ContainSubstring(leaked))
		},
		Entry("a path", "open /var/lib/localai/x.gguf", "var/lib"),
		Entry("a path after a colon", "stat:/home/someone/x", "someone"),
		Entry("a file URL", "file:///opt/data/x", "opt"),
		Entry("a Windows path", `open C:\Users\someone\x`, "someone"),
		Entry("a relative path", "open data/models/x", "models"),
		Entry("userinfo in a URL", "get https://user:pw0rd@registry.example/v2/", "pw0rd"),
		Entry("a signed URL", "get https://registry.example/b?sig=abc123", "abc123"),
		Entry("a token", "token=abc123 refused", "abc123"),
		Entry("an address", "dial tcp 10.1.2.3:443: refused", "10.1.2.3"),
		Entry("a lookup of a host name", "lookup box.internal on [fd00::1]:53: no such host", "fd00"),
	)

	It("refuses a status of no job", func() {
		status, _ := r.call(OpModelsStatus, `{}`)
		Expect(status).To(Equal(http.StatusBadRequest))
	})
})
