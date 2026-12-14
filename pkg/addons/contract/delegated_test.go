// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Delegated host operations", func() {
	It("negotiates destination selectors and preserves an empty list on the wire", func() {
		Expect(NotificationDestinationsFeatureLevel).To(Equal(uint64(38)))
		m, err := ParseManifest(fixture())
		Expect(err).NotTo(HaveOccurred())
		m.FeatureLevel = NotificationDestinationsFeatureLevel
		host := compatible()
		Expect(ValidateManifest(m, host)).To(Succeed())
		host.FeatureLevel = 37
		Expect(ValidateManifest(m, host)).To(HaveOccurred())
		var old DelegationView
		Expect(json.Unmarshal([]byte(`{"connections":[{"name":"old"}]}`), &old)).To(Succeed())
		Expect(old.NotificationDestinations).To(BeFalse())
		Expect(old.Connections[0].Default).To(BeNil())
		req := NotifyRequest{Text: "Hello", DefaultDestinationIDs: &[]string{}}
		data, err := json.Marshal(req)
		Expect(err).NotTo(HaveOccurred())
		Expect(data).To(MatchJSON(`{"text":"Hello","defaultDestinationIds":[]}`))
		id := strings.Repeat("a", 32)
		req.ConnectionID = id
		Expect(req.Validate()).To(HaveOccurred())
		req.DefaultDestinationIDs = nil
		req.DestinationID = id
		Expect(req.Validate()).To(Succeed())
		req.ConnectionID = ""
		Expect(req.Validate()).To(HaveOccurred())
	})
	It("checks the text, the actions and the expiry of a notify request", func() {
		r := NotifyRequest{Text: "Build failed", Actions: []MessageAction{{ID: "retry", Label: "Retry"}, {ID: "ignore", Label: "Ignore"}}}
		Expect(r.Validate()).To(Succeed())
		Expect(r.ExpiresInSeconds).To(Equal(DefaultNotifyExpiry))

		for _, bad := range []NotifyRequest{
			{Text: ""},
			{Text: "   "},
			{Text: strings.Repeat("x", MaxNotifyText+1)},
			{Text: "hidden‮text"},
			{Text: "bell\x07"},
			{Text: "ok", Delegation: "someone-else"},
			{Text: "ok", Actions: []MessageAction{{ID: "a", Label: "Yes"}, {ID: "a", Label: "No"}}},
			{Text: "ok", Actions: []MessageAction{{ID: "a", Label: "Yes"}, {ID: "b", Label: "yes!"}}},
			{Text: "ok", Actions: []MessageAction{{ID: "a b", Label: "Yes"}}},
			{Text: "ok", Actions: []MessageAction{{ID: strings.Repeat("a", MaxNotifyActionID+1), Label: "Yes"}}},
			{Text: "ok", Actions: []MessageAction{{ID: "a", Label: ""}}},
			{Text: "ok", Actions: make([]MessageAction, MaxMessageActions+1)},
			{Text: "ok", ExpiresInSeconds: MinNotifyExpiry - 1},
			{Text: "ok", ExpiresInSeconds: MaxNotifyExpiry + 1},
		} {
			Expect(bad.Validate()).To(HaveOccurred(), "%+v", bad)
		}
		ok := NotifyRequest{Text: "line one\nline two\ttab", Delegation: "dlg_abcdefghijklmnopqrst", ExpiresInSeconds: MinNotifyExpiry}
		Expect(ok.Validate()).To(Succeed())
	})

	It("checks the arguments of a tool call", func() {
		r := ToolCallRequest{Name: "web_search"}
		Expect(r.Validate()).To(Succeed())
		Expect(string(r.Arguments)).To(Equal("{}"))
		for _, bad := range []ToolCallRequest{
			{},
			{Name: strings.Repeat("a", 129)},
			{Name: "x", Delegation: "someone-else"},
			{Name: "x", AgentID: "a b"},
			{Name: "x", Arguments: json.RawMessage(`[1]`)},
			{Name: "x", Arguments: json.RawMessage(`null`)},
			{Name: "x", Arguments: json.RawMessage(`{"q":"` + strings.Repeat("x", MaxToolArgumentsBytes) + `"}`)},
		} {
			Expect(bad.Validate()).To(HaveOccurred(), "%.80v", bad)
		}
	})

	It("checks a post into a conversation as it checks a notification", func() {
		const handle = "cnv_abcdefghijklmnopqrst"
		r := ConversationPostRequest{Conversation: handle, Text: "done"}
		Expect(r.Validate()).To(Succeed())
		Expect(r.ExpiresInSeconds).To(Equal(DefaultNotifyExpiry))
		for _, bad := range []ConversationPostRequest{
			{Text: "x"},
			{Conversation: "chat-1", Text: "x"},
			{Conversation: handle},
			{Conversation: handle, Text: "hidden\u202etext"},
			{Conversation: handle, Text: "x", Actions: make([]MessageAction, MaxMessageActions+1)},
		} {
			Expect(bad.Validate()).To(HaveOccurred(), "%+v", bad)
		}
	})

	It("compares reply words without case, spaces or end punctuation", func() {
		Expect(ReplyWord("  Snooze   Later! ")).To(Equal("snooze later"))
		Expect(ReplyWord("OK.")).To(Equal("ok"))
	})

	It("bounds the wait and the limit of an actions request", func() {
		r := ActionsRequest{}
		Expect(r.Validate()).To(Succeed())
		Expect(r.Limit).To(Equal(DefaultActionsLimit))
		Expect((&ActionsRequest{WaitSeconds: MaxActionsWait + 1}).Validate()).To(HaveOccurred())
		Expect((&ActionsRequest{Limit: MaxActionsLimit + 1}).Validate()).To(HaveOccurred())
		Expect((&ActionsRequest{WaitSeconds: -1}).Validate()).To(HaveOccurred())
	})

	It("checks the outer shape of a chat request", func() {
		msg := json.RawMessage(`{"role":"user","content":"hi"}`)
		tool := json.RawMessage(`{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}`)
		Expect(ChatRequest{Messages: []json.RawMessage{msg}, Tools: []json.RawMessage{tool}, ResponseFormat: json.RawMessage(`{"type":"json_schema","json_schema":{"name":"x","schema":{"type":"object"}}}`)}.Validate()).To(Succeed())
		Expect(ChatRequest{}.Validate()).To(HaveOccurred())
		Expect(ChatRequest{Messages: []json.RawMessage{json.RawMessage(`{"role":"owner"}`)}}.Validate()).To(HaveOccurred())
		Expect(ChatRequest{Messages: []json.RawMessage{json.RawMessage(`"text"`)}}.Validate()).To(HaveOccurred())
		Expect(ChatRequest{Messages: []json.RawMessage{msg}, Tools: []json.RawMessage{json.RawMessage(`{"type":"code"}`)}}.Validate()).To(HaveOccurred())
		Expect(ChatRequest{Messages: []json.RawMessage{msg}, ResponseFormat: json.RawMessage(`{"type":"xml"}`)}.Validate()).To(HaveOccurred())
		Expect(ChatRequest{Messages: []json.RawMessage{msg}, MaxTokens: MaxChatTokens + 1}.Validate()).To(HaveOccurred())
		Expect(ChatRequest{Messages: []json.RawMessage{msg}, Delegation: "x"}.Validate()).To(HaveOccurred())
	})

	It("takes media in a chat request only as data: URLs, so the host fetches nothing", func() {
		part := func(p string) ChatRequest {
			return ChatRequest{Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"text","text":"look"},` + p + `]}`)}}
		}
		Expect(part(`{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}`).Validate()).To(Succeed())
		Expect(part(`{"type":"input_audio","input_audio":{"data":"AAAA","format":"wav"}}`).Validate()).To(Succeed())
		// A shape the route cannot read is refused too.
		Expect(part(`{"type":"image_url","image_url":"https://example.com/a.png"}`).Validate()).To(HaveOccurred())
		// The content key in another case is the content too.
		Expect(ChatRequest{Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":"hi","CONTENT":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}`)}}.Validate()).To(HaveOccurred())
		for _, p := range []string{
			`{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}`,
			`{"type":"image_url","image_url":{"url":"http://10.0.0.1/a.png"}}`,
			`{"type":"image","image_url":{"url":"HTTPS://example.com/a.png"}}`,
			`{"type":"audio_url","audio_url":{"url":"http://example.com/a.wav"}}`,
			`{"type":"video_url","video_url":{"url":"file:///etc/passwd"}}`,
			// Keys in another case, repeated keys, at each level: the
			// route decodes them as encoding/json does.
			`{"type":"image_url","IMAGE_URL":{"url":"https://example.com/a.png"}}`,
			`{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"},"Image_Url":{"url":"https://example.com/a.png"}}`,
			`{"type":"image_url","Image_Url":{"url":"data:image/png;base64,AAAA"},"image_url":{"url":"https://example.com/a.png"}}`,
			`{"type":"image_url","image_url":{"URL":"https://example.com/a.png"}}`,
			`{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA","Url":"https://example.com/a.png"}}`,
			`{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"},"image_url":{"url":"https://example.com/a.png"}}`,
			`{"TYPE":"Video_URL","Video_Url":{"uRl":"https://example.com/v.mp4"}}`,
			`{"type":"text","audio_url":{"url":"https://example.com/a.wav"}}`,
		} {
			Expect(part(p).Validate()).To(MatchError(Or(ContainSubstring("data:"), ContainSubstring("must be written"))), p)
		}
	})

	It("checks an agent run request and a poll", func() {
		Expect(AgentRunRequest{Input: "summarize this"}.Validate()).To(Succeed())
		Expect(AgentRunRequest{Data: json.RawMessage(`{"items":[1,2]}`), WaitSeconds: MaxAgentWait}.Validate()).To(Succeed())
		Expect(AgentRunRequest{}.Validate()).To(HaveOccurred())
		Expect(AgentRunRequest{Input: "   "}.Validate()).To(HaveOccurred())
		Expect(AgentRunRequest{Input: strings.Repeat("x", MaxAgentInputBytes+1)}.Validate()).To(HaveOccurred())
		Expect(AgentRunRequest{Input: strings.Repeat("x", MaxAgentInputBytes-5), Data: json.RawMessage(`{"a":1}`)}.Validate()).To(HaveOccurred())
		Expect(AgentRunRequest{Data: json.RawMessage(`[1]`)}.Validate()).To(HaveOccurred())
		Expect(AgentRunRequest{Data: json.RawMessage(`null`)}.Validate()).To(HaveOccurred())
		Expect(AgentRunRequest{Input: "x", WaitSeconds: MaxAgentWait + 1}.Validate()).To(HaveOccurred())
		Expect(AgentRunRequest{Input: "x", Delegation: "nope"}.Validate()).To(HaveOccurred())
		Expect(AgentResultRequest{Run: "abc-123"}.Validate()).To(Succeed())
		Expect(AgentResultRequest{}.Validate()).To(HaveOccurred())
		Expect(AgentResultRequest{Run: "../x"}.Validate()).To(HaveOccurred())
		Expect(AgentResultRequest{Run: "a", WaitSeconds: -1}.Validate()).To(HaveOccurred())
		Expect(AgentResultRequest{Run: "a", Delegation: "x"}.Validate()).To(HaveOccurred())
	})

	It("knows the shape of a delegation ID", func() {
		Expect(ValidDelegationID("dlg_abcdefghijklmnopqrst")).To(BeTrue())
		Expect(ValidDelegationID("dlg_ABCDEFGHIJKLMNOPQRST")).To(BeFalse())
		Expect(ValidDelegationID("user-1")).To(BeFalse())
	})

	It("keeps the argument names clear of identity and authority names", func() {
		for _, name := range []string{"delegation", "text", "actions", "expiresInSeconds", "waitSeconds", "limit", "model", "messages", "tools", "tool_choice", "response_format", "max_tokens", "temperature", "top_p", "stop", "seed"} {
			Expect(ForbiddenToolProperty(name)).To(BeFalse(), name)
		}
	})
})

var _ = Describe("several delegated agents", func() {
	It("is a feature level of this host that no manifest field needs", func() {
		Expect(HostFeatureLevel).To(BeNumerically(">=", DelegatedAgentsFeatureLevel))
	})

	It("tells a host that lists the agents from an older one", func() {
		var old, none, one DelegationView
		Expect(json.Unmarshal([]byte(`{"delegation":"dlg_aaaaaaaaaaaaaaaaaaaa","agent":{"name":"A","tools":1}}`), &old)).To(Succeed())
		Expect(old.ListsAgents()).To(BeFalse())
		Expect(old.Agent.Name).To(Equal("A"))
		Expect(json.Unmarshal([]byte(`{"delegation":"","agents":[]}`), &none)).To(Succeed())
		Expect(none.ListsAgents()).To(BeTrue())
		Expect(json.Unmarshal([]byte(`{"delegation":"d","agents":[{"id":"a1","name":"A"}]}`), &one)).To(Succeed())
		Expect(one.Agents).To(Equal([]DelegationAgentRef{{ID: "a1", Name: "A"}}))
	})

	It("keeps the request of a run as it was when no agent is named", func() {
		b, err := json.Marshal(AgentRunRequest{Delegation: "dlg_aaaaaaaaaaaaaaaaaaaa", Input: "x"})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).NotTo(ContainSubstring("agentId"))
		Expect(AgentRunRequest{Input: "x", AgentID: "a1"}.Validate()).To(Succeed())
		for _, bad := range []string{"a b", "../a", strings.Repeat("a", 65)} {
			Expect(AgentRunRequest{Input: "x", AgentID: bad}.Validate()).NotTo(Succeed(), bad)
		}
	})
})

var _ = Describe("agent runs that wait", func() {
	It("is a feature level of this host that no manifest field needs", func() {
		Expect(HostFeatureLevel).To(BeNumerically(">=", AgentRunWaitFeatureLevel))
		Expect(AgentRunWaitFeatureLevel).To(BeNumerically(">", DelegatedAgentsFeatureLevel))
	})

	It("writes the limit of an agent only when it has one", func() {
		none, err := json.Marshal(DelegationAgentRef{ID: "a1", Name: "A"})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(none)).NotTo(ContainSubstring("runsAtOnce"))
		one, err := json.Marshal(DelegationAgentRef{ID: "a1", Name: "A", RunsAtOnce: 3})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(one)).To(ContainSubstring(`"runsAtOnce":3`))
	})

	It("writes the place of a waiting run", func() {
		b, err := json.Marshal(AgentRunResult{Delegation: "d", Run: "r", Status: AgentRunWaiting, Place: 2})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(ContainSubstring(`"status":"waiting"`))
		Expect(string(b)).To(ContainSubstring(`"place":2`))
	})
})
