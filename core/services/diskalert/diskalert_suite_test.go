package diskalert

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestDiskAlert(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Disk alert test suite")
}
