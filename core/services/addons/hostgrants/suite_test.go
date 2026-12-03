// SPDX-License-Identifier: MIT
package hostgrants

import (
	"testing"

	"github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Ginkgo is not dot-imported here: its Context would clash with ours.
func TestHostGrantsSpecs(t *testing.T) {
	RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Host grants")
}
