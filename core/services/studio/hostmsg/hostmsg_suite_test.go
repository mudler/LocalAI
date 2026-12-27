// SPDX-License-Identifier: MIT
package hostmsg_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestHostmsgSpecs(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Host message catalog specs")
}
