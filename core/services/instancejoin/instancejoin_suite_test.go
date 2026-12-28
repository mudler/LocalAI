package instancejoin_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestInstanceJoin(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Instance join Suite")
}
