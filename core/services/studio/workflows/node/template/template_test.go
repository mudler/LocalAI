package template_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/template"
)

func TestTemplate(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Workflow step templates")
}

var _ = Describe("Placeholders", func() {
	It("gives one text input for each name", func() {
		Expect(template.Inputs("{a} {b} {a}", "{c} {b} {1} {}")).To(Equal([]fields.Field{
			{Path: "a", Type: fields.Text}, {Path: "b", Type: fields.Text}, {Path: "c", Type: fields.Text},
		}))
		Expect(template.Inputs("no names")).To(BeNil())
	})

	It("fills scalars as they are, the rest as JSON, and missing values with nothing", func() {
		values := map[string]any{"s": "x", "b": true, "l": []any{"y"}, "n": nil}
		Expect(template.Fill("{s} {b} {l} [{n}{gone}]", values)).To(Equal(`x true ["y"] []`))
	})

	It("cuts by runes", func() {
		Expect(template.Cut("éé", 2)).To(Equal("éé"))
		Expect(template.Cut("ééé", 2)).To(Equal("é…"))
	})
})
