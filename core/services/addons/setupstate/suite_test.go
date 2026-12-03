// SPDX-License-Identifier: MIT
package setupstate

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestSetupState(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "add-on setup state suite")
}
