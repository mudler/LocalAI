// SPDX-License-Identifier: MIT
package userlimit

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestUserLimit(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "add-on user limit suite")
}
