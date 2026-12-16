// SPDX-License-Identifier: MIT
package tools_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/studio/internal/store"
	"github.com/mudler/LocalAI/addons/studio/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("Studio history in an incognito request", func() {
	const sentinel = "Sentinel-7f3a9c-Incognito"
	var (
		rt  *tools.Runtime
		dir string
		ctx = context.Background()
	)
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		st, err := store.Open(dir)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = st.Close() })
		rt = tools.New(st)
	})
	holds := func() bool {
		GinkgoHelper()
		found := false
		Expect(filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			if err == nil && bytes.Contains(b, []byte(sentinel)) {
				found = true
			}
			return err
		})).To(Succeed())
		return found
	}
	put := func(level, id string) map[string]any {
		GinkgoHelper()
		e := env("ann", map[string]any{"tool": "ui-history-put", "entries": []any{map[string]any{
			"id": id, "type": "image", "createdAt": 1, "entry": map[string]any{"id": id, "prompt": sentinel},
		}}})
		e.Request.Privacy = level
		res, err := rt.Read(ctx, e)
		Expect(err).NotTo(HaveOccurred())
		var out map[string]any
		Expect(json.Unmarshal(res.Payload, &out)).To(Succeed())
		return out
	}

	It("saves no entry of a zero-retention call and refuses each one", func() {
		out := put(contract.PrivacyZeroRetention, "z1")
		Expect(out["saved"]).To(BeEmpty())
		Expect(out["refused"]).To(HaveLen(1))
		Expect(out["refused"].([]any)[0].(map[string]any)["error"]).To(ContainSubstring("zero retention"))
		Expect(holds()).To(BeFalse())
	})

	It("saves the entries of a memory-off call", func() {
		out := put(contract.PrivacyMemoryOff, "m1")
		Expect(out["saved"]).To(HaveLen(1))
		Expect(holds()).To(BeTrue(), "the scan finds what the store keeps")
	})
})
