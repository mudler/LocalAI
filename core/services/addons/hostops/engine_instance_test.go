// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakeUpdateSettings struct {
	current UpdateSettings
	patches []UpdateSettingsPatch
	err     error
}

func (f *fakeUpdateSettings) UpdateSettings(context.Context) (UpdateSettings, error) {
	return f.current, nil
}

func (f *fakeUpdateSettings) SetUpdateSettings(_ context.Context, p UpdateSettingsPatch) (UpdateSettings, error) {
	if f.err != nil {
		return UpdateSettings{}, f.err
	}
	f.patches = append(f.patches, p)
	return f.current, nil
}

var _ = Describe("Update setting operations", func() {
	ops := []string{OpUpdateSettingsGet, OpUpdateSettingsSet}
	var (
		host *fakeUpdateSettings
		r    *instanceRig
	)
	BeforeEach(func() {
		host = &fakeUpdateSettings{current: UpdateSettings{AutoUpgradeAddons: true}}
		r = newInstanceRig(func(r *instanceRig) error { return RegisterUpdateSettings(r.f.b, host, r.audit) }, ops...)
	})

	It("reads the two switches", func() {
		status, body := r.call(OpUpdateSettingsGet, `{}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(MatchJSON(`{"result":{"autoUpgradeBackends":false,"autoUpgradeAddons":true,"autoUpgradeBackendsLocked":false}}`))
	})

	It("changes only the switch named, and records it", func() {
		status, body := r.call(OpUpdateSettingsSet, `{"autoUpgradeBackends":false}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(host.patches).To(HaveLen(1))
		Expect(host.patches[0].AutoUpgradeBackends).To(HaveValue(BeFalse()))
		Expect(host.patches[0].AutoUpgradeAddons).To(BeNil())
		Expect(r.audited).To(Equal([]string{
			"settings.updates.set " + instanceAddon + " autoUpgradeBackends=false requested",
			"settings.updates.set " + instanceAddon + " autoUpgradeBackends=false done",
		}))
	})

	DescribeTable("refuses anything else",
		func(args string) {
			status, body := r.call(OpUpdateSettingsSet, args)
			Expect(status).To(Equal(http.StatusBadRequest), body)
			Expect(host.patches).To(BeEmpty())
		},
		Entry("nothing", `{}`),
		Entry("null", `{"autoUpgradeAddons":null}`),
		Entry("another setting", `{"autoUpgradeAddons":true,"chats_host_exec":"on"}`),
		Entry("a stored name", `{"auto_upgrade_addons":true}`),
		Entry("the lock", `{"autoUpgradeBackendsLocked":false}`),
		Entry("text", `{"autoUpgradeAddons":"true"}`),
	)

	It("says why a locked switch is refused", func() {
		host.err = Refuse("set by the deployment")
		status, body := r.call(OpUpdateSettingsSet, `{"autoUpgradeBackends":true}`)
		Expect(status).To(Equal(http.StatusConflict), body)
		Expect(body).To(ContainSubstring("set by the deployment"))
		Expect(r.audited).To(ContainElement(HaveSuffix(" refused")))
	})

	It("changes nothing for the candidate of an upgrade", func() {
		r.candidate(ops...)
		status, body := r.call(OpUpdateSettingsSet, `{"autoUpgradeAddons":true}`)
		Expect(status).To(Equal(http.StatusConflict), body)
		Expect(body).To(ContainSubstring("not_committed"))
		Expect(host.patches).To(BeEmpty())
		status, _ = r.call(OpUpdateSettingsGet, `{}`)
		Expect(status).To(Equal(http.StatusOK))
	})
})
