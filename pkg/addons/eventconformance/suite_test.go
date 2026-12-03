// SPDX-License-Identifier: MIT
package eventconformance

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestEventConformanceSuite(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Event conformance checks")
}
