// SPDX-License-Identifier: MIT
package managedcreds_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestManagedCreds(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Managed credentials Suite")
}
