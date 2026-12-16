package convert_test

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/convert"
)

// #12665: the start-up warning counts the items of the root area that a server
// with accounts and no legacy owner leaves behind.
var _ = Describe("items of no owner", func() {
	rootPool := func(dir string) {
		write(filepath.Join(dir, "pool.json"), mustJSON(map[string]any{
			"Root":           map[string]any{"name": "Root", "model": "m", "system_prompt": "x"},
			alice + ":Owned": map[string]any{"name": alice + ":Owned", "model": "m", "system_prompt": "x"},
		}))
	}

	It("counts the root items when no legacy owner is set", func() {
		dir := GinkgoT().TempDir()
		rootPool(dir)
		r := run(convert.Sources{StateDir: dir, AuthEnabled: true}, newTargets(), memMarks())
		it, _ := find(r, convert.KindAgent, "Root")
		Expect(it.Reason).To(Equal(convert.ReasonNoOwner), "item = %+v", it)
		Expect(r.Unowned()).To(Equal(1))
	})

	It("counts none when a legacy owner keeps them", func() {
		dir := GinkgoT().TempDir()
		rootPool(dir)
		r := run(convert.Sources{StateDir: dir, AuthEnabled: true, RootOwner: alice}, newTargets(), memMarks())
		Expect(r.Unowned()).To(BeZero())
	})

	It("counts none on a server without accounts", func() {
		dir := GinkgoT().TempDir()
		rootPool(dir)
		r := run(convert.Sources{StateDir: dir}, newTargets(), memMarks())
		Expect(r.Unowned()).To(BeZero())
	})
})
