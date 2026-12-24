// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/mudler/LocalAI/addons/github/githubtest"
	"github.com/mudler/LocalAI/addons/github/internal/ghapi"
	"github.com/mudler/LocalAI/addons/github/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("get-pr-checks", func() {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	var (
		srv  *githubtest.Server
		repo *githubtest.Repo
		rt   *tools.Runtime
		now  = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	)
	BeforeEach(func() {
		srv = githubtest.New()
		DeferCleanup(srv.Close)
		srv.AddToken(token, "octo")
		repo = srv.AddRepo("acme/widgets")
		repo.CheckRuns = map[string][]githubtest.CheckRun{}
		repo.Statuses = map[string][]githubtest.Status{}
		repo.PRs = []*githubtest.PR{{Number: 2, State: "open", HeadSHA: sha}}
		rt = tools.New(&ghapi.Client{Base: srv.URL, HTTP: srv.Client(), Now: func() time.Time { return now }})
	})

	run := func(args map[string]any) (map[string]any, []byte, error) {
		args["tool"] = "get-pr-checks"
		if _, ok := args["repo"]; !ok {
			args["repo"] = "acme/widgets"
		}
		raw, _ := json.Marshal(args)
		res, err := rt.Read(context.Background(), contract.Envelope{Request: contract.Request{AddonID: "github", Arguments: raw, Credential: token, ResourceKey: "acme/widgets"}})
		if err != nil {
			return nil, nil, err
		}
		var r reply
		Expect(json.Unmarshal(res.Payload, &r)).To(Succeed())
		Expect(r.Untrusted).To(BeTrue())
		return r.Data, res.Payload, nil
	}
	ok := func(args map[string]any) map[string]any {
		d, _, err := run(args)
		Expect(err).NotTo(HaveOccurred())
		return d
	}
	pass := func(name string) githubtest.CheckRun {
		return githubtest.CheckRun{Name: name, Status: "completed", Conclusion: "success", URL: "https://github.com/acme/widgets/runs/1"}
	}

	It("returns check runs and commit statuses of the head of a pull request", func() {
		repo.CheckRuns[sha] = []githubtest.CheckRun{pass("build")}
		repo.Statuses[sha] = []githubtest.Status{{Context: "ci/legacy", State: "success", URL: "https://ci.example/1"}}
		d := ok(map[string]any{"number": 2})
		Expect(d["sha"]).To(Equal(sha))
		Expect(d["state"]).To(Equal("pass"))
		Expect(d["checks"]).To(ConsistOf(
			map[string]any{"type": "check_run", "name": "build", "state": "completed", "conclusion": "success", "result": "pass", "url": "https://github.com/acme/widgets/runs/1"},
			map[string]any{"type": "status", "name": "ci/legacy", "state": "success", "result": "pass", "url": "https://ci.example/1"},
		))
	})

	DescribeTable("summarises",
		func(status, conclusion, legacy, want string) {
			repo.CheckRuns[sha] = []githubtest.CheckRun{pass("ok"), {Name: "x", Status: status, Conclusion: conclusion}}
			if legacy != "" {
				repo.Statuses[sha] = []githubtest.Status{{Context: "l", State: legacy}}
			}
			Expect(ok(map[string]any{"sha": sha})["state"]).To(Equal(want))
		},
		Entry("skipped and neutral pass", "completed", "skipped", "", "pass"),
		Entry("a running check is pending", "in_progress", "", "", "pending"),
		Entry("a failed check", "completed", "failure", "", "fail"),
		Entry("a cancelled check", "completed", "cancelled", "", "fail"),
		Entry("a failed status", "completed", "success", "error", "fail"),
		Entry("a pending status", "completed", "success", "pending", "pending"),
		Entry("failure wins over pending", "queued", "", "failure", "fail"),
	)

	It("is pending, not passed, when nothing has reported", func() {
		d := ok(map[string]any{"sha": sha})
		Expect(d["state"]).To(Equal("pending"))
		Expect(d["total"]).To(BeNumerically("==", 0))
		Expect(d["note"]).To(ContainSubstring("no check"))
	})

	It("reads every page and lists what failed first within the size limit", func() {
		for i := range 250 {
			repo.CheckRuns[sha] = append(repo.CheckRuns[sha], pass(fmt.Sprintf("job %d %s", i, strings.Repeat("<", 1000))))
			repo.Statuses[sha] = append(repo.Statuses[sha], githubtest.Status{Context: fmt.Sprint(i), State: "success", URL: "https://ci.example/" + strings.Repeat("&", 2000)})
		}
		repo.CheckRuns[sha] = append(repo.CheckRuns[sha], githubtest.CheckRun{Name: "last", Status: "completed", Conclusion: "failure"})
		d, payload, err := run(map[string]any{"sha": sha})
		Expect(err).NotTo(HaveOccurred())
		Expect(len(payload)).To(BeNumerically("<=", tools.MaxPayload))
		Expect(d["state"]).To(Equal("fail"))
		Expect(d["total"]).To(BeNumerically("==", 501))
		list := d["checks"].([]any)
		Expect(list[0].(map[string]any)["name"]).To(Equal("last"))
		Expect(len(list)).To(BeNumerically("<=", tools.MaxEntries))
		Expect(d["omitted"]).To(BeNumerically("==", 501-len(list)))
	})

	It("does not say pass when there is more than it reads", func() {
		for i := range 1001 {
			repo.CheckRuns[sha] = append(repo.CheckRuns[sha], pass(fmt.Sprint(i)))
		}
		d := ok(map[string]any{"sha": sha})
		Expect(d["state"]).To(Equal("unknown"))
		Expect(d["incomplete"]).To(BeTrue())
	})

	It("says which source the token cannot read, and does not say pass", func() {
		repo.Statuses[sha] = []githubtest.Status{{Context: "l", State: "success"}}
		srv.Fail("/repos/acme/widgets/commits/"+sha+"/check-runs", 403)
		d := ok(map[string]any{"sha": sha})
		Expect(d["state"]).To(Equal("unknown"))
		Expect(d["unavailable"]).To(ConsistOf(ContainSubstring("check runs")))
		Expect(d["checks"]).To(HaveLen(1))
		repo.Statuses[sha][0].State = "failure"
		Expect(ok(map[string]any{"sha": sha})["state"]).To(Equal("fail"))
	})

	It("is refused with the status when the token can read neither", func() {
		srv.Fail("/repos/acme/widgets/commits/", 403)
		_, _, err := run(map[string]any{"sha": sha})
		up, found := contract.UpstreamOf(err)
		Expect(found).To(BeTrue())
		Expect(up.Status).To(Equal(403))
		Expect(up.Hint).To(ContainSubstring("Commit statuses: read"))
	})

	DescribeTable("reports why GitHub limits the calls",
		func(limit func(), status int, reason string) {
			limit()
			_, _, err := run(map[string]any{"number": 2})
			Expect(err).To(MatchError(protocol.ErrBadRequest))
			up, found := contract.UpstreamOf(err)
			Expect(found).To(BeTrue())
			Expect(up.Status).To(Equal(status))
			Expect(contract.CleanHint(up.Hint)).To(Equal(up.Hint))
			Expect(up.Hint).To(ContainSubstring(reason))
		},
		Entry("primary", func() { srv.LimitPrimary(now.Add(90 * time.Second)) }, 403, "primary rate limit (no requests left). Wait 90 s"),
		Entry("secondary", func() { srv.LimitSecondary(17) }, 403, "secondary rate limit. Wait 17 s"),
		Entry("429", func() { srv.Limit429() }, 429, "Wait 60 s"),
	)

	It("takes exactly one of a number and a commit, and keeps to the allowed repository", func() {
		for _, a := range []map[string]any{{}, {"number": 2, "sha": sha}, {"sha": "main"}, {"sha": "../x"}, {"number": -1}, {"repo": "other/repo", "sha": sha}} {
			_, _, err := run(a)
			Expect(err).To(MatchError(protocol.ErrBadRequest), fmt.Sprint(a))
		}
		Expect(srv.Calls()).To(BeEmpty())
	})
})
