// SPDX-License-Identifier: MIT
package brandlayer

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestBrandLayer(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Add-on branding layer")
}
