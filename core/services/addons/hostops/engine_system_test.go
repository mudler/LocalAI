// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const instanceAddon = "fixture-distro"

// instanceRig serves the instance operations to one add-on in the background.
type instanceRig struct {
	f       *fixture
	audited []string
	auditor error
}

func newInstanceRig(register func(r *instanceRig) error, ops ...string) *instanceRig {
	r := &instanceRig{f: newFixture(func(string, string) bool { return false })}
	Expect(register(r)).To(Succeed())
	grants := map[string]Reason{}
	for _, op := range ops {
		grants[op] = ReasonNone
	}
	r.f.h = r.f.b.HandlerForRuntime(instanceAddon, "secret", &liveAuthority{grants: grants}, 1, "")
	return r
}

func (r *instanceRig) audit(op, addonID, target, _, outcome string) error {
	r.audited = append(r.audited, op+" "+addonID+" "+target+" "+outcome)
	return r.auditor
}

func (r *instanceRig) call(op, args string) (int, string) {
	status, out := r.f.call("secret", "background", op, args)
	body, err := json.Marshal(out)
	Expect(err).NotTo(HaveOccurred())
	return status, string(body)
}

// candidate makes the process the one of an upgrade that has not committed.
func (r *instanceRig) candidate(ops ...string) {
	grants := map[string]Reason{}
	for _, op := range ops {
		grants[op] = ReasonNone
	}
	r.f.b.SetCandidate(func(string, uint64) (string, string, bool) { return "u1", "id", true })
	r.f.h = r.f.b.HandlerForRuntime(instanceAddon, "secret", &liveAuthority{grants: grants}, 2, "")
}

type fakeSystem struct{ err error }

func (f fakeSystem) SystemInfo(context.Context) (SystemInfo, error) {
	return SystemInfo{Version: "v1", OS: "linux", Arch: "arm64", CPUs: 8, RAMBytes: 64, VRAMBytes: 32,
		GPUs: []SystemGPU{{Vendor: "nvidia", Name: "GPU", VRAMBytes: 32}}, Capability: "nvidia"}, f.err
}

var _ = Describe("system.info", func() {
	var host *fakeSystem
	var r *instanceRig
	BeforeEach(func() {
		host = &fakeSystem{}
		r = newInstanceRig(func(r *instanceRig) error { return RegisterSystemInfo(r.f.b, host) }, OpSystemInfo)
	})

	It("answers the machine, with these fields and no other", func() {
		status, body := r.call(OpSystemInfo, `{}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(MatchJSON(`{"result":{"version":"v1","os":"linux","arch":"arm64","cpus":8,"ramBytes":64,
			"gpus":[{"vendor":"nvidia","name":"GPU","vramBytes":32}],"vramBytes":32,"capability":"nvidia"}}`))
	})

	It("refuses arguments", func() {
		status, _ := r.call(OpSystemInfo, `{"all":true}`)
		Expect(status).To(Equal(http.StatusBadRequest))
	})

	It("answers unavailable without the cause", func() {
		host.err = errors.New("open /var/lib/x: denied")
		status, body := r.call(OpSystemInfo, `{}`)
		Expect(status).To(Equal(http.StatusServiceUnavailable))
		Expect(body).NotTo(ContainSubstring("/var/lib"))
	})

	It("answers the candidate of an upgrade, with the grants it will have", func() {
		r.candidate(OpSystemInfo)
		status, body := r.call(OpSystemInfo, `{}`)
		Expect(status).To(Equal(http.StatusOK), body)
	})
})
