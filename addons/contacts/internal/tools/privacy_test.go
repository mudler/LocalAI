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

	"github.com/mudler/LocalAI/addons/contacts/internal/store"
	"github.com/mudler/LocalAI/addons/contacts/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// holds reports whether a file under dir contains the sentinel.
func holds(dir, sentinel string) bool {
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

var _ = Describe("contacts in an incognito request", func() {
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
	call := func(level, action string, args map[string]any) map[string]any {
		GinkgoHelper()
		e := env("ann", action, action, args)
		e.Request.Privacy = level
		var res contract.Result
		var err error
		if action == "act" {
			res, err = rt.Act(ctx, e)
		} else {
			res, err = rt.Read(ctx, e)
		}
		Expect(err).NotTo(HaveOccurred())
		var out map[string]any
		Expect(json.Unmarshal(res.Payload, &out)).To(Succeed())
		return out
	}

	DescribeTable("saves nothing of a zero-retention call and says so",
		func(action, create, update string) {
			out := call(contract.PrivacyZeroRetention, action, map[string]any{"tool": create, "name": sentinel})
			Expect(out["ok"]).To(BeFalse())
			Expect(out["error"]).To(ContainSubstring("zero retention"))
			Expect(holds(dir, sentinel)).To(BeFalse())

			kept := call("", action, map[string]any{"tool": create, "name": "Marco"})
			Expect(kept["ok"]).To(BeTrue())
			id := kept["contact"].(map[string]any)["id"]
			out = call(contract.PrivacyZeroRetention, action, map[string]any{"tool": update, "id": id, "name": sentinel})
			Expect(out["ok"]).To(BeFalse())
			Expect(holds(dir, sentinel)).To(BeFalse())
			got := call("", "read", map[string]any{"tool": "contact-get", "id": id})
			Expect(got["contact"].(map[string]any)["name"]).To(Equal("Marco"))
		},
		Entry("a chat tool", "act", "contact-create", "contact-update"),
		Entry("the page", "read", "ui-contact-create", "ui-contact-update"),
	)

	It("still saves a memory-off call, and deletes in a zero-retention one", func() {
		out := call(contract.PrivacyMemoryOff, "act", map[string]any{"tool": "contact-create", "name": sentinel})
		Expect(out["ok"]).To(BeTrue())
		Expect(holds(dir, sentinel)).To(BeTrue(), "the scan finds what a store keeps")
		id := out["contact"].(map[string]any)["id"]
		out = call(contract.PrivacyZeroRetention, "act", map[string]any{"tool": "contact-delete", "id": id})
		Expect(out["ok"]).To(BeTrue())
	})
})
