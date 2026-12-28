package previousversions_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestPreviousVersions(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Previous versions suite")
}
