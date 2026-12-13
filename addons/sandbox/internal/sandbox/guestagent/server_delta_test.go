package guestagent_test

import (
	"context"
	"net"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox/guestagent"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = DescribeTable("a health answer says whether a delta layer is stacked",
	func(delta bool, want string) {
		host, guest := net.Pipe()
		go (&guestagent.Server{Delta: delta}).ServeConn(guest)
		got, err := guestagent.Health(context.Background(), host)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(want))
	},
	Entry("with one", true, guestagent.CapDelta),
	Entry("without", false, ""),
)
