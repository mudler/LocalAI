// SPDX-License-Identifier: MIT
package worker

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Two workers with sibling models directories", func() {
	It("keep their own records of staged models", func() {
		base := GinkgoT().TempDir()
		for _, dir := range []string{"one", "two"} {
			models := filepath.Join(base, dir)
			Expect(os.MkdirAll(models, 0o750)).To(Succeed())
			store, err := (Config{ModelsPath: models}).newStagedModels("n-"+dir, nil, nil)
			Expect(err).ToNot(HaveOccurred())
			done, err := store.Receive(context.Background(), "m", filepath.Join(models, "m", "w.bin"), 0, 0)
			Expect(err).ToNot(HaveOccurred())
			done(true)
		}
		records, err := filepath.Glob(filepath.Join(base, "data", "staged-models*.json*"))
		Expect(err).ToNot(HaveOccurred())
		Expect(records).To(HaveLen(2))
	})
})
