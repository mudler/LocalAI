package loadoutcome_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestLoadOutcome(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Load outcome suite")
}
