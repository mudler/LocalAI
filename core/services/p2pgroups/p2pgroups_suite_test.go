package p2pgroups_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestP2PGroups(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "P2P sharing groups test suite")
}
