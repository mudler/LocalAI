package modelcollector_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestModelCollector(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Models reclaim collector test suite")
}
