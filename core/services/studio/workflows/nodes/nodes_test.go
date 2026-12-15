package nodes_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes"
)

func TestNodes(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Workflow kinds")
}

var _ = Describe("Registry", func() {
	It("holds every kind once, with a translation key", func() {
		kinds := nodes.Registry().Kinds()
		ids := make([]string, len(kinds))
		for i, k := range kinds {
			ids[i] = k.Kind
			Expect(k.Label).To(HavePrefix("automations.kinds."))
		}
		Expect(ids).To(Equal([]string{"addon", "agent", "decision", "extractor", "filter", "inbox", "paths", "send", "start"}))
	})
})
