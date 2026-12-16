package model_test

import (
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("MemoryFitFromLoadMetadata", func() {
	DescribeTable("extracts the memory_fit object of the load metadata",
		func(metadata, want string) {
			got := model.MemoryFitFromLoadMetadata([]byte(metadata))
			if want == "" {
				Expect(got).To(BeNil())
				return
			}
			Expect(string(got)).To(Equal(want))
		},
		Entry("no metadata", "", ""),
		Entry("not JSON", "loaded", ""),
		Entry("no report", `{"other":1}`, ""),
		Entry("null report", `{"memory_fit":null}`, ""),
		Entry("a report", `{"memory_fit":{"status":"unchanged"},"other":1}`, `{"status":"unchanged"}`),
	)

	It("keeps the report on the loaded instance until the next load replaces it", func() {
		m := model.NewModel("m", "", nil)
		Expect(m.MemoryFit()).To(BeNil())
		m.SetMemoryFit([]byte(`{"status":"adjusted"}`))
		Expect(string(m.MemoryFit())).To(Equal(`{"status":"adjusted"}`))
		m.SetMemoryFit(nil)
		Expect(m.MemoryFit()).To(BeNil())
	})
})

var _ = Describe("EngineDefaultsFromLoadMetadata", func() {
	It("extracts the engine_defaults object next to memory_fit", func() {
		metadata := []byte(`{"memory_fit":{"status":"unchanged"},"engine_defaults":{"devices":[],"switches":[]}}`)
		Expect(string(model.EngineDefaultsFromLoadMetadata(metadata))).To(Equal(`{"devices":[],"switches":[]}`))
		Expect(model.EngineDefaultsFromLoadMetadata([]byte(`{"memory_fit":{"status":"unchanged"}}`))).To(BeNil())
		Expect(model.EngineDefaultsFromLoadMetadata([]byte(`{"engine_defaults":null}`))).To(BeNil())
	})

	It("keeps the report on the loaded instance until the next load replaces it", func() {
		m := model.NewModel("m", "", nil)
		Expect(m.EngineDefaults()).To(BeNil())
		m.SetEngineDefaults([]byte(`{"devices":[]}`))
		Expect(string(m.EngineDefaults())).To(Equal(`{"devices":[]}`))
		m.SetEngineDefaults(nil)
		Expect(m.EngineDefaults()).To(BeNil())
	})
})
