package nibharness

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the key of a repeated call", func() {
	key := func(name, args string) string { return repeatKey(name, json.RawMessage(args)) }

	It("does not depend on the order of the keys or the white space", func() {
		Expect(key("t", `{"a":1,"b":{"y":2,"x":1}}`)).To(Equal(key("t", ` { "b": {"x":1, "y":2}, "a": 1 } `)))
	})

	It("tells apart other tools, other values and large numbers", func() {
		Expect(key("t", `{"a":1}`)).ToNot(Equal(key("u", `{"a":1}`)))
		Expect(key("t", `{"a":1}`)).ToNot(Equal(key("t", `{"a":2}`)))
		Expect(key("t", `{"id":9007199254740993}`)).ToNot(Equal(key("t", `{"id":9007199254740992}`)))
	})

	It("takes no arguments, null and an empty object as the same call", func() {
		Expect(key("t", ``)).To(Equal(key("t", `{}`)))
		Expect(key("t", `null`)).To(Equal(key("t", `{}`)))
	})
})
