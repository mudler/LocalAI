// SPDX-License-Identifier: MIT
package openai

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/openai/respcoord"
	"github.com/mudler/LocalAI/core/http/endpoints/openai/types"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("realtime create_response", func() {
	decode := func(mode, setting string) *types.TurnDetectionUnion {
		var td types.TurnDetectionUnion
		Expect(json.Unmarshal([]byte(`{"type":"`+mode+`"`+setting+`}`), &td)).To(Succeed())
		return &td
	}

	DescribeTable("commits a VAD turn without a response when disabled",
		func(mode string) {
			s := &Session{TurnDetection: decode(mode, `,"create_response":false`),
				InputAudioTranscription: &types.AudioTranscription{},
				ModelInterface:          &fakeModel{cfg: &config.ModelConfig{}, transcribeFinal: &schema.TranscriptionResult{Text: "hello there"}},
				ModelConfig:             &config.ModelConfig{}, respSink: newResponseSink()}
			DeferCleanup(s.respSink.shutdown)
			conv, tr := &Conversation{}, &fakeTransport{}
			committed := make(chan struct{})
			s.issueCommit(context.Background(), respcoord.SourceVAD, func(turnCtx context.Context, slot *commitSlot) {
				commitUtteranceWithTranscript(turnCtx, []byte{1, 2, 3, 4}, nil, nil, "", s, conv, tr, slot)
				close(committed)
			})
			Eventually(committed).Should(BeClosed())
			Expect(tr.countEvents(types.ServerEventTypeConversationItemInputAudioTranscriptionCompleted)).To(Equal(1))
			Expect(tr.countEvents(types.ServerEventTypeResponseCreated)).To(BeZero())
			conv.Lock.Lock()
			defer conv.Lock.Unlock()
			Expect(conv.Items).To(HaveLen(1))
			Expect(conv.Items[0].User.Content[0].Transcript).To(Equal("hello there"))
		},
		Entry("server", "server_vad"), Entry("semantic", "semantic_vad"),
	)

	DescribeTable("echoes an explicit false through JSON",
		func(mode string) {
			raw, err := json.Marshal(decode(mode, `,"create_response":false`))
			Expect(err).NotTo(HaveOccurred())
			var fields map[string]any
			Expect(json.Unmarshal(raw, &fields)).To(Succeed())
			Expect(fields).To(HaveKeyWithValue("create_response", false))
		}, Entry("server", "server_vad"), Entry("semantic", "semantic_vad"),
	)

	It("keeps the default session responding", func() {
		raw, err := json.Marshal(defaultTurnDetection(nil))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(`"create_response":true`))
	})
})
