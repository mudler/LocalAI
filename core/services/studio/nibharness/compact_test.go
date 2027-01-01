package nibharness_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/services/studio/nibharness"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

type resumeDoc struct {
	History []openai.ChatCompletionMessage `json:"history"`
	Context []openai.ChatCompletionMessage `json:"context"`
}

var _ = Describe("compaction on request", func() {
	It("summarises the older messages and the exported state is the compacted one", func() {
		llm := &recordingLLM{}
		hs := start(llm, session.HarnessEnv{})
		for i := range 8 {
			send(hs, fmt.Sprintf("message %d %s", i, strings.Repeat("words ", 40)))
		}
		comp, ok := hs.(session.Compactor)
		Expect(ok).To(BeTrue(), "the chat session compacts on request")
		before, after, err := comp.Compact(context.Background())
		Expect(err).NotTo(HaveOccurred())
		Expect(after).To(BeNumerically("<", before), "before %d after %d", before, after)

		raw, err := hs.Export()
		Expect(err).NotTo(HaveOccurred())
		var st resumeDoc
		Expect(json.Unmarshal(raw, &st)).To(Succeed())
		Expect(len(st.Context)).To(BeNumerically("<", 16), "the context holds a summary and the last messages")
		var all strings.Builder
		for _, m := range st.Context {
			all.WriteString(m.Content)
		}
		Expect(all.String()).NotTo(ContainSubstring("message 0 "), "the oldest message is in the summary, not verbatim")
		Expect(all.String()).To(ContainSubstring("message 7 "), "the last messages stay")
	})

	It("finds nothing to compact in a short conversation", func() {
		llm := &recordingLLM{}
		hs := start(llm, session.HarnessEnv{})
		send(hs, "hi")
		before, after, err := hs.(session.Compactor).Compact(context.Background())
		Expect(err).NotTo(HaveOccurred())
		Expect(after).To(Equal(before))
	})
})

var _ = Describe("what a compaction took out", func() {
	readFile := session.Tool{
		Name: "read_file", Description: "read a file", Schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
		Run: func(context.Context, json.RawMessage) (string, error) {
			return "", errors.New("the path has a name that is not allowed")
		},
	}
	offered := func(llm *recordingLLM) []string { return llm.tools[len(llm.tools)-1] }

	// The studio closes the harness after each turn, so the chat reads the
	// artifact in a harness started again from the exported state.
	compactedState := func() []byte {
		llm := &recordingLLM{}
		hs := start(llm, session.HarnessEnv{Tools: []session.Tool{readFile}})
		for i := range 8 {
			send(hs, fmt.Sprintf("message %d %s", i, strings.Repeat("words ", 40)))
		}
		Expect(offered(llm)).To(Equal([]string{"read_file"}), "nothing to read yet, so no tool for it")
		_, _, err := hs.(session.Compactor).Compact(context.Background())
		Expect(err).NotTo(HaveOccurred())
		raw, err := hs.Export()
		Expect(err).NotTo(HaveOccurred())
		return raw
	}
	// toolResult is the result of the call that llm made.
	toolResult := func(llm *callingLLM) string {
		last := llm.messages[len(llm.messages)-1]
		for _, m := range last {
			if m.Role == "tool" && m.ToolCallID == "call-1" {
				return m.Content
			}
		}
		return ""
	}

	It("is read with the tool that the summary names", func() {
		raw := compactedState()
		var st resumeDoc
		Expect(json.Unmarshal(raw, &st)).To(Succeed())
		var note string
		for _, m := range st.Context {
			if strings.Contains(m.Content, "artifact://") {
				note = m.Content
			}
		}
		named := regexp.MustCompile(`(artifact://\d+) — use the (\w+) tool`).FindStringSubmatch(note)
		Expect(named).NotTo(BeNil(), "the summary says how to read the artifact: %s", note)

		llm := &callingLLM{call: named[2], args: fmt.Sprintf(`{"path":%q}`, named[1])}
		hs := startLLM(llm, session.HarnessEnv{Tools: []session.Tool{readFile}, Resume: raw})
		send(hs, "what was my first message?")
		Expect(offered(&llm.recordingLLM)).To(ContainElements("read_file", named[2], "search_artifacts"))
		Expect(toolResult(llm)).To(ContainSubstring("message 0 words"))
	})

	It("is searched", func() {
		llm := &callingLLM{call: "search_artifacts", args: `{"pattern":"message 0"}`}
		hs := startLLM(llm, session.HarnessEnv{Tools: []session.Tool{readFile}, Resume: compactedState()})
		send(hs, "what was my first message?")
		Expect(toolResult(llm)).To(HavePrefix("artifact://1, line 1:"))
	})

	It("is read in a chat saved with a summary that names nib's own read tool", func() {
		raw, err := json.Marshal(map[string]any{
			"context":   []openai.ChatCompletionMessage{{Role: "user", Content: "SUMMARY\n\nFull conversation before compaction is available at artifact://13 — use the read tool with this path to page through it"}},
			"artifacts": []map[string]any{{"id": 13, "tool": "compaction", "created": "2026-12-01T00:00:00Z", "content": "user: message 0 words\n"}},
		})
		Expect(err).NotTo(HaveOccurred())
		llm := &callingLLM{call: "read_artifact", args: `{"path":"artifact://13"}`}
		hs := startLLM(llm, session.HarnessEnv{Tools: []session.Tool{readFile}, Resume: raw})
		send(hs, "what was my first message?")
		Expect(toolResult(llm)).To(ContainSubstring("message 0 words"))
	})
})

var _ = Describe("TranscriptState", func() {
	It("starts after the last cleared marker and skips the markers", func() {
		entries := []session.Entry{
			{Role: session.RoleUser, Text: "old question"},
			{Role: session.RoleAssistant, Text: "old answer"},
			{Role: session.RoleCleared},
			{Role: session.RoleUser, Text: "new question"},
			{Role: session.RoleCompacted, Text: session.CompactedText(10, 5)},
			{Role: session.RoleAssistant, Text: "new answer"},
		}
		raw, err := nibharness.TranscriptState(entries)
		Expect(err).NotTo(HaveOccurred())
		var st resumeDoc
		Expect(json.Unmarshal(raw, &st)).To(Succeed())
		Expect(st.History).To(HaveLen(2))
		Expect(st.History[0].Content).To(Equal("new question"))
		Expect(st.History[1].Content).To(Equal("new answer"))

		raw, err = nibharness.TranscriptState(entries[:3])
		Expect(err).NotTo(HaveOccurred())
		Expect(raw).To(BeNil(), "nothing after the marker: no state")
	})

	It("names the files of a scoped chat's messages where its tools see them", func() {
		a := workspace.Actor{Principal: "alice", ChatID: "c1"}.Fenced(
			workspace.FenceRoot{Node: 10, Mode: workspace.ModeWrite}, workspace.FenceRoot{Node: 11, Mode: workspace.ModeWrite})
		place := session.NewPlace(workspace.View{Actor: a, Mounts: []workspace.Mount{
			{Path: "/users/alice/Acme", At: session.GuestHome, Mode: workspace.ModeWrite, NodeID: 10},
			{Path: "/users/alice/Chats/Plan", At: session.GuestChat, Mode: workspace.ModeWrite, NodeID: 11},
		}})
		entries := []session.Entry{{Role: session.RoleUser, Text: "sum it", Attachments: []session.Attachment{{Path: "/Chats/Plan/q1.csv", Name: "q1.csv"}}}}
		raw, err := nibharness.TranscriptStateIn(entries, place)
		Expect(err).NotTo(HaveOccurred())
		var st resumeDoc
		Expect(json.Unmarshal(raw, &st)).To(Succeed())
		Expect(st.History[0].Content).To(Equal("sum it\n\nThe user attached these files:\n- /workspace/chat/q1.csv"))

		raw, err = nibharness.TranscriptState(entries)
		Expect(err).NotTo(HaveOccurred())
		Expect(json.Unmarshal(raw, &st)).To(Succeed())
		Expect(st.History[0].Content).To(HaveSuffix("- /workspace/home/Chats/Plan/q1.csv"), "an unscoped chat keeps the home path")
	})

	It("keeps the messages sent to go on with a goal and leaves the other goal lines out", func() {
		entries := []session.Entry{
			{Role: session.RoleGoal, Note: session.GoalLineSet, Text: "ship it"},
			{Role: session.RoleGoal, Note: session.GoalLineContinue, Text: "Work toward this goal now", Rev: 1},
			{Role: session.RoleAssistant, Text: "step one"},
			{Role: session.RoleGoal, Note: session.GoalLineDone, Text: "shipped"},
		}
		raw, err := nibharness.TranscriptState(entries)
		Expect(err).NotTo(HaveOccurred())
		var st resumeDoc
		Expect(json.Unmarshal(raw, &st)).To(Succeed())
		Expect(st.History).To(HaveLen(2))
		Expect(st.History[0].Role).To(Equal("user"))
		Expect(st.History[0].Content).To(Equal("Work toward this goal now"))
		Expect(st.History[1].Content).To(Equal("step one"))
	})
})
