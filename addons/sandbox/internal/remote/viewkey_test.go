// SPDX-License-Identifier: MIT

package remote_test

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

var _ = Describe("View keys over the host operations", func() {
	view := workspace.View{Mounts: []workspace.Mount{{Path: "/", At: "home", Mode: workspace.ModeWrite}}}

	It("takes the key from the host, with and without a tree", func() {
		s, h, dir := newStore()
		h.answers["workspace.materialize"] = map[string]any{"viewKey": "abc", "revision": 4}
		key, err := s.ViewKey(ctxOf("op1"), view)
		Expect(err).ToNot(HaveOccurred())
		Expect(key).To(Equal("abc"))
		Expect(h.calls[0].args).To(HaveKeyWithValue("key", true))
		Expect(h.calls[0].args).ToNot(HaveKey("dir"))
		rev, key, err := s.MaterializeKeyed(ctxOf("op1"), view, filepath.Join(dir, "bases", "tmp"))
		Expect(err).ToNot(HaveOccurred())
		Expect(rev).To(Equal(int64(4)))
		Expect(key).To(Equal("abc"))
		Expect(h.calls[1].args).To(HaveKeyWithValue("dir", "bases/tmp"))
	})

	It("fails with a host that gives no key", func() {
		s, h, dir := newStore()
		h.answers["workspace.materialize"] = map[string]any{"revision": 4}
		_, err := s.ViewKey(ctxOf("op1"), view)
		Expect(err).To(HaveOccurred())
		_, _, err = s.MaterializeKeyed(ctxOf("op1"), view, filepath.Join(dir, "bases"))
		Expect(err).To(HaveOccurred())
	})
})
