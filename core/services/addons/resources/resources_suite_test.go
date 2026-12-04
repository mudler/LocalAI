// SPDX-License-Identifier: MIT
package resources

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestResourcesSpecs(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Addon resources")
}
