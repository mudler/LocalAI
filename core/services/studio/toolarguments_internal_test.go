package studio

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/core/services/localaitools"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/session"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The guards of the voice tools decide on the action of a call. A call whose
// arguments they cannot read does not reach the tool.
var _ = Describe("a call of a voice tool that cannot be read", func() {
	chat := builtins.Chat{Origin: session.OriginConnector}

	DescribeTable("is refused in a messaging chat",
		func(name, args string) {
			ran := false
			tools := []session.Tool{{Name: name, Run: func(context.Context, json.RawMessage) (string, error) {
				ran = true
				return "ran", nil
			}}}
			tools = (&Service{}).guardVoiceProfile(tools, chat, nil)
			tools = guardMessagingRegistry(tools, chat)
			_, err := tools[0].Run(context.Background(), json.RawMessage(args))
			Expect(err).To(MatchError(ContainSubstring("arguments")))
			Expect(ran).To(BeFalse())
		},
		Entry("voice, a list", localaitools.ToolVoice, `["identify"]`),
		Entry("face, cut short", localaitools.ToolFace, `{"action":"identify"`),
		Entry("voice_profile, text", localaitools.ToolVoiceProfile, `"delete"`),
		Entry("voice_profile, two objects", localaitools.ToolVoiceProfile, `{"action":"list"}{"action":"delete"}`),
	)
})
