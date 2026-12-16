// SPDX-License-Identifier: MIT
package gateway

import (
	"context"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the installed add-ons list", func() {
	It("names the preinstall entries that failed, only when there are any", func() {
		actor := contract.Actor{UserID: "admin", CredentialID: "key:admin", Mode: "named-user"}
		m := ownerManager(actor, true)
		g := &Gateway{Manager: m, Revalidate: func(context.Context, contract.Actor) error { return nil }}
		list := func() string {
			GinkgoHelper()
			out, err := g.Dispatch(context.Background(), actor, contract.Request{OperationID: "list", Action: "addons-installed", Arguments: []byte(`{}`)})
			Expect(err).NotTo(HaveOccurred())
			return string(out.Payload)
		}
		Expect(list()).NotTo(ContainSubstring("preinstallFailures"))
		m.SetPreinstallFailures([]apps.PreinstallFailure{{AddonID: "fixture-distro", Code: "bundle_refused", Reason: "refused"}})
		Expect(list()).To(ContainSubstring(`"preinstallFailures":[{"addonId":"fixture-distro","code":"bundle_refused","reason":"refused"}]`))
	})
})
