package p2pagent_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestP2PAgent(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "P2P agent chat test suite")
}
