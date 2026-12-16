// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
)

var _ = Describe("The spool of staged files", func() {
	It("is in the blob folder, and loses its orphans at start", func() {
		root := GinkgoT().TempDir()
		spool := filepath.Join(root, "chats", "blobs", "spool")
		Expect(os.MkdirAll(spool, 0o700)).To(Succeed())
		orphan := filepath.Join(spool, strings.Repeat("0", 32))
		Expect(os.WriteFile(orphan, []byte("left by a restart"), 0o600)).To(Succeed())
		old := time.Now().Add(-48 * time.Hour)
		Expect(os.Chtimes(orphan, old, old)).To(Succeed())

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		cfg := config.NewApplicationConfig(config.WithContext(ctx), config.WithDataPath(root))
		cfg.DisableChatsIndexFiles = true
		app := &Application{applicationConfig: cfg}
		Expect(app.initStudioFiles()).To(Succeed())
		DeferCleanup(func() { _ = app.studioFilesIndex.Close() })

		Eventually(orphan).ShouldNot(BeAnExistingFile())
		key, _, err := app.StudioFiles().StageFile(ctx, strings.NewReader("x"), 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(filepath.Join(spool, key)).To(BeARegularFile())
	})
})
