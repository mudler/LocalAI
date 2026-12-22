package p2psharing_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestP2PSharing(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "P2P sharing center")
}
