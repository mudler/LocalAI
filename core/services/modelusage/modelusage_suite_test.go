package modelusage_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestModelUsage(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Model usage test")
}
