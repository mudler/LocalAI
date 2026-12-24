package addons

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("how long the installed versions take runs that follow the agent", func() {
	status := func(current uint64, takes ...bool) Status {
		st := Status{Generation: current}
		for i, t := range takes {
			g := Generation{Number: uint64(i + 1)}
			if t {
				g.Receipt.Manifest.Capabilities.Delegation = &contract.DelegationCapability{RunTools: contract.RunToolsAgent}
			}
			st.Generations = append(st.Generations, g)
		}
		return st
	}

	It("counts from the first version of the unbroken run up to the installed one", func() {
		Expect(runToolsSince(status(3, true, true, true))).To(Equal(uint64(1)))
		Expect(runToolsSince(status(3, true, false, true))).To(Equal(uint64(3)))
		Expect(runToolsSince(status(2, true, false))).To(BeZero())
		// A later generation that did not replace the installed one says
		// nothing.
		Expect(runToolsSince(status(1, true, false))).To(Equal(uint64(1)))
	})
})
