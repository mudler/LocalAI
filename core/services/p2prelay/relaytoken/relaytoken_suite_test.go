package relaytoken_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestRelayToken(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "relaytoken suite")
}
