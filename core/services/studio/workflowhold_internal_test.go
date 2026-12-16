package studio

import (
	"context"
	"encoding/json"
	"log/slog"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/localaitools"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

var _ = Describe("the calls of a workflow chat", func() {
	// In the chat of an agent step, every call of a tool that does not only read
	// waits for a person, not only the calls of add-on actions: MCP tools, the
	// tools that spend, file writes, commands and jobs on this machine. Their
	// writes are not declared, so they count as calls that may send or delete.
	// A send to the owner's approved channels needs no approval of its own.
	It("holds every undeclared write", func() {
		// No workflow host: the hold cannot find the step, so a held call
		// answers callNoStepText and never runs. A call that is not held runs.
		s := &Service{log: slog.Default()}
		all := builtins.ActPolicy{Held: builtins.ActGrants()}
		ctx := context.Background()
		ranTool := func(name string) (session.Tool, *int) {
			n := 0
			return session.Tool{Name: name, Provider: BuiltinProvider, Run: func(context.Context, json.RawMessage) (string, error) {
				n++
				return "ran", nil
			}}, &n
		}
		var client string
		for n := range clientToolNames {
			client = n
			break
		}
		builtinCases := []struct {
			name, args string
			held       bool
		}{
			{"write_file", `{"path":"/a.txt","content":"x"}`, true},
			{"edit_file", `{"path":"/a.txt"}`, true},
			{"move_file", `{"from":"/a.txt","to":"/b.txt"}`, true},
			{"delete_file", `{"path":"/a.txt"}`, true},
			{commandTool, `{"command":"rm -rf x"}`, true},
			{jobTool, `{"action":"start","command":"sleep 1"}`, true},
			{jobTool, `{"action":"list"}`, false},
			{client, `{}`, true},
			{localaitools.ToolVoiceProfile, `{"action":"create"}`, true},
			{localaitools.ToolVoiceProfile, `{"action":"list"}`, false},
			{SendMessageName, `{"text":"hi"}`, false},
			{"read_file", `{"path":"/a.txt"}`, false},
		}
		for _, origin := range []string{session.OriginWorkflow, session.OriginTrigger} {
			rec := session.ChatRecord{ID: "c", Principal: "u", Origin: origin, OriginID: "x"}
			for _, c := range builtinCases {
				tool, n := ranTool(c.name)
				// bash must be there for the job tool to be gated as a call of
				// bash on this machine.
				bash, _ := ranTool(commandTool)
				gated := s.gateBuiltinActsWith(rec, all, []session.Tool{tool, bash})[0]
				out, err := gated.Run(ctx, json.RawMessage(c.args))
				Expect(err).NotTo(HaveOccurred(), "%s %s", origin, c.name)
				wantHeld := c.held && origin == session.OriginWorkflow
				if wantHeld {
					Expect(*n).To(BeZero(), "%s: %s %s ran without a person's approval", origin, c.name, c.args)
					Expect(out).To(Equal(callNoStepText), "%s: %s %s", origin, c.name, c.args)
				} else {
					Expect(*n).To(Equal(1), "%s: %s %s was held or refused: %q", origin, c.name, c.args, out)
					Expect(out).To(Equal("ran"), "%s: %s %s", origin, c.name, c.args)
				}
			}
			// An MCP tool is external: it needs act.spend, and it is held.
			mcp, n := ranTool("search_tickets")
			mcp.Provider = ""
			out, _ := s.gateAct(rec, all, mcp, builtins.ActTool{Name: mcp.Name, Class: builtins.ClassSpend}).Run(ctx, json.RawMessage(`{}`))
			if origin == session.OriginWorkflow {
				Expect(*n).To(BeZero(), "an MCP tool ran in an agent step without approval")
				Expect(out).To(Equal(callNoStepText))
			}
			if origin == session.OriginTrigger {
				Expect(*n).To(Equal(1), "an MCP tool of a trigger run with act.spend did not run: %q", out)
			}
		}
	})

	// An add-on tool that declares what it does is held only when it can send
	// or delete; one that declares nothing is held, and a read is never held.
	It("holds add-on calls by their effects", func() {
		s := &Service{log: slog.Default()}
		all := builtins.ActPolicy{Held: builtins.ActGrants()}
		rec := session.ChatRecord{ID: "c", Principal: "u", Origin: session.OriginWorkflow, OriginID: "x"}
		cases := []struct {
			d    AddonTool
			held bool
		}{
			{AddonTool{AddonID: "notes", Action: true}, true},
			{AddonTool{AddonID: "notes", Action: true, Effects: []string{"changes"}}, false},
			{AddonTool{AddonID: "notes", Action: true, Effects: []string{"changes", "reads_outside"}}, false},
			{AddonTool{AddonID: "notes", Action: true, Effects: []string{"changes", "deletes"}}, true},
			{AddonTool{AddonID: "notes", Action: true, Effects: []string{"sends"}}, true},
			{AddonTool{AddonID: "notes"}, false},
		}
		for _, c := range cases {
			n := 0
			tool := session.Tool{Name: "addon__notes__t", Run: func(context.Context, json.RawMessage) (string, error) { n++; return "ran", nil }}
			out, _ := s.gateAddonAct(rec, all, tool, c.d).Run(context.Background(), json.RawMessage(`{}`))
			Expect(n == 0).To(Equal(c.held), "action=%v effects=%v: %q", c.d.Action, c.d.Effects, out)
		}
	})
})
