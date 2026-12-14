// SPDX-License-Identifier: MIT
package packaging_test

import (
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("runtime image packages", func() {
	It("installs git in the requirements stage that every runtime image inherits, for git plugin sources", func() {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "Dockerfile"))
		Expect(err).NotTo(HaveOccurred())
		dockerfile := strings.ReplaceAll(string(data), "\\\n", " ")
		start := strings.Index(dockerfile, " AS requirements\n")
		Expect(start).To(BeNumerically(">=", 0))
		stage := dockerfile[start:]
		if end := strings.Index(stage, "\nFROM "); end >= 0 {
			stage = stage[:end]
		}
		Expect(stage).To(MatchRegexp(`apt-get install [^&]*\sgit(\s|$)`))
	})
})
