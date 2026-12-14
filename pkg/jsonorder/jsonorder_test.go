package jsonorder_test

import (
	"encoding/json"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/jsonorder"
)

func TestJSONOrder(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "jsonorder")
}

var _ = Describe("Marshal", func() {
	DescribeTable("orders keys like the original",
		func(value, like, want string) {
			var v any
			Expect(json.Unmarshal([]byte(value), &v)).To(Succeed())
			got, err := jsonorder.Marshal(v, []byte(like))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(got)).To(Equal(want))
		},
		Entry("at every level", `{"b":{"d":1,"c":2},"a":[{"f":1,"e":2}]}`, `{"b": {"d":0,"c":0}, "a": [{"f":0,"e":0}]}`,
			`{"b":{"d":1,"c":2},"a":[{"f":1,"e":2}]}`),
		Entry("with added keys last and removed keys gone", `{"a":1,"z":2,"new":3}`, `{"z":0,"gone":0,"a":0}`, `{"z":2,"a":1,"new":3}`),
		Entry("when a value changed its kind", `{"b":{"y":1,"x":2},"a":null}`, `{"b":[1],"a":{"k":1}}`, `{"b":{"x":2,"y":1},"a":null}`),
		Entry("keeping scalars, large numbers and escapes", `{"s":"<a>","n":12345678}`, `{"s":0,"n":0}`, `{"s":"\u003ca\u003e","n":12345678}`),
		Entry("without an original", `{"b":1,"a":2}`, ``, `{"a":2,"b":1}`),
		Entry("with an original that is not JSON", `{"b":1,"a":2}`, `{`, `{"a":2,"b":1}`),
	)
})
