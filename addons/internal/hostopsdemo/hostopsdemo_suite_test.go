// SPDX-License-Identifier: MIT
package hostopsdemo_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestHostOpsDemo(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Delegated host operations reference add-on")
}
