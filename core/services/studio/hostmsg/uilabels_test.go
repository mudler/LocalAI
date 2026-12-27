// SPDX-License-Identifier: MIT
package hostmsg_test

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The notes that tell a model about a control of the web UI name the control
// with the words the interface shows, so that a model that answers in the
// language of the person says the same word as the button. The ui.* keys hold
// those words; these specs keep them equal to the locale files of the web UI.
var _ = Describe("the words of the web UI in the notes for the model", func() {
	root := filepath.Join("..", "..", "..", "http", "react-ui", "public", "locales")
	read := func(lang, file string) map[string]any {
		raw, err := os.ReadFile(filepath.Join(root, lang, file+".json"))
		Expect(err).NotTo(HaveOccurred(), "the %s locale of the interface", lang)
		var m map[string]any
		Expect(json.Unmarshal(raw, &m)).To(Succeed(), "%s/%s.json", lang, file)
		return m
	}
	dig := func(m map[string]any, path ...string) string {
		var cur any = m
		for _, p := range path {
			next, ok := cur.(map[string]any)
			if !ok {
				return ""
			}
			cur = next[p]
		}
		s, _ := cur.(string)
		return s
	}

	It("are the words of the interface in every language", func() {
		for _, lang := range hostmsg.Languages {
			chats, addons := read(lang, "chats"), read(lang, "addons")
			for key, want := range map[string]string{
				// The Undo button of a change in the chat.
				"ui.undo": dig(chats, "tool", "undo"),
				// The button that opens the approval of a change that waits.
				"ui.review": dig(chats, "tool", "card", "review"),
				// The title of the Add-ons page.
				"ui.addons": dig(addons, "title"),
			} {
				Expect(want).NotTo(BeEmpty(), "%s: the interface has no word for %s", lang, key)
				Expect(hostmsg.In(lang).T(key)).To(Equal(want), "%s: %s", lang, key)
			}
		}
	})

	It("are named in the notes, and no English word is left in another language", func() {
		for _, lang := range hostmsg.Languages {
			v := hostmsg.In(lang)
			undo := v.T("note.undoable", "undo", v.T("ui.undo"))
			held := v.T("note.held_web", "why", "", "review", v.T("ui.review"))
			Expect(undo).To(ContainSubstring(v.T("ui.undo")), lang)
			Expect(held).To(ContainSubstring(v.T("ui.review")), lang)
			if lang != hostmsg.English {
				Expect(undo).NotTo(ContainSubstring("Undo"), lang)
				Expect(held).NotTo(ContainSubstring("Review and confirm"), lang)
			}
		}
	})
})
