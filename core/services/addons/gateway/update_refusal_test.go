// SPDX-License-Identifier: MIT
package gateway

import (
	"fmt"
	"net/http"

	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the answer to an update refused for host access", Label("updates"), func() {
	DescribeTable("names the refusal instead of a failed upgrade",
		func(refusal *addons.HostRequirementsRefusal, kind string) {
			f, typed := updateOutcome(fmt.Errorf("%w: %w", addons.ErrOperationFailed, refusal))
			Expect(typed).To(BeTrue())
			Expect(f.Type).To(Equal(kind))
			Expect(f.Status).To(Equal(http.StatusForbidden))
			Expect(f.Message).To(Equal(refusal.Error()))
		},
		Entry("an approval is needed", &addons.HostRequirementsRefusal{SourceChanged: true}, "approval_required"),
		Entry("the policy blocks an operation", &addons.HostRequirementsRefusal{Summary: hostops.RequestSummary{DeniedRequired: []string{"models.install"}}}, "blocked_by_policy"),
	)
})
