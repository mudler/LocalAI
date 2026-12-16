package studio

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("nodeName", func() {
	It("resolves the name of a node with a bounded context", func() {
		var deadline time.Time
		s := &Service{d: Deps{NodeName: func(ctx context.Context, id string) string {
			deadline, _ = ctx.Deadline()
			if id == "node-id-1" {
				return "gpu-box"
			}
			return ""
		}}}
		Expect(s.nodeName("node-id-1")).To(Equal("gpu-box"))
		Expect(deadline).NotTo(BeZero())
		Expect(time.Until(deadline)).To(BeNumerically("<=", nodeNameTimeout))
		Expect(s.nodeName("gone")).To(BeEmpty())
	})

	It("does not ask the registry without a node or a resolver", func() {
		asked := false
		s := &Service{d: Deps{NodeName: func(context.Context, string) string { asked = true; return "x" }}}
		Expect(s.nodeName("")).To(BeEmpty())
		Expect(asked).To(BeFalse())
		Expect((&Service{}).nodeName("node-id-1")).To(BeEmpty())
	})
})
