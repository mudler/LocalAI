// SPDX-License-Identifier: MIT
package stagedcollector_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestStagedCollector(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Staged models reclaim test suite")
}
