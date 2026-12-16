// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("an event that an event caused, with no chat", func() {
	// A delivery and an automation's tool step have no chat: the owner did
	// not make the change.
	It("is not the owner's change", func() {
		r := newWatchRig(nil)
		due := r.sh.clock.Now().Add(26 * 60 * 60 * 1e9)
		Expect(r.host.Emit(context.Background(), studio.EmitInput{Owner: alice, Addon: "notes", Decl: notesDecl("created"),
			Payload: notesPayload("1", "From a delivery", due, ""), Chain: contract.EventChain{Trace: "ev-a", Hops: 1}})).To(Succeed())
		run := r.waitEnded(r.watch.ID)
		var f map[string]any
		Expect(json.Unmarshal([]byte(run.Payload), &f)).To(Succeed())
		Expect(f["by"]).To(Equal("an agent"))
	})
})
