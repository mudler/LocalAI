// SPDX-License-Identifier: MIT
package eventdemo_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestEventDemo(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Event demo add-on")
}
