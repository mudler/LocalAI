package studio_test

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtinskills"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
)

// An agent with a folder, with no files, or of a project is delegated like any
// other, and its runs for an add-on are fenced as its chats are.
var _ = Describe("an add-on run of a fenced agent", func() {
	ctx := context.Background()
	const dlg = "dlg_aaaaaaaaaaaaaaaaaaaa"
	// The end of the message of a run: the key the rig's script answers.
	const asked = "in your last message."

	var (
		r      *projRig
		mu     sync.Mutex
		policy studio.AddonRunPolicy
		addons *fakeAddons
	)
	BeforeEach(func() {
		addons = &fakeAddons{tools: map[string][]studio.AddonTool{alice: {addonTool("crm", "find")}}}
		r = newProjRigWith(func(d *studio.Deps) {
			d.AddonTools = addons
			d.AddonRunPolicy = func(_ context.Context, owner, id, _ string) (studio.AddonRunPolicy, bool, error) {
				mu.Lock()
				defer mu.Unlock()
				return policy, owner == alice && id == dlg, nil
			}
		})
		r.put("/Notes/a.txt", "inside notes")
	})

	folderAgent := func() agents.Agent {
		a, err := r.svc.SaveAgentWithFolder(ctx, alice, agents.Agent{Name: "Folder", Model: "m"}, &studio.AgentFolderWrite{Path: "/Notes", Mode: agents.FolderRead})
		Expect(err).NotTo(HaveOccurred())
		return a
	}
	chats := func() []session.ChatRecord {
		list, err := r.svc.List(ctx, alice, 100)
		Expect(err).NotTo(HaveOccurred())
		return list
	}
	chatFolders := func() int {
		kids, err := r.sh.files.Store().List(ctx, r.user, session.ChatsPath(alice))
		if err != nil {
			return 0
		}
		return len(kids)
	}
	names := func(c studio.AddonRunChoices) []string {
		var out []string
		for _, t := range c.Tools {
			out = append(out, t.Name)
		}
		return out
	}
	// runAll allows every listed tool, runs the agent and returns the run.
	runAll := func(ag agents.Agent, steps ...studiotest.ToolStep) (string, []studiotest.ToolResult) {
		GinkgoHelper()
		choices, err := r.svc.AddonRunTools(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		mu.Lock()
		policy = studio.AddonRunPolicy{AddonID: "notes", AgentID: ag.ID, Acts: choices.Acts, Tools: choices.Tools}
		mu.Unlock()
		r.mu.Lock()
		r.steps[asked] = steps
		r.mu.Unlock()
		before := len(r.h.Results())
		id, err := r.svc.StartAddonRun(ctx, alice, studio.AddonRunInput{Delegation: dlg, AddonID: "notes", AgentID: ag.ID, Input: "go"})
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() bool {
			st, err := r.svc.AddonRun(ctx, alice, dlg, id)
			Expect(err).NotTo(HaveOccurred())
			return !st.Running
		}, 10*time.Second, 20*time.Millisecond).Should(BeTrue())
		// The run offers exactly what the person was shown: each tool has the
		// definition that was listed.
		Expect(r.h.ToolNames(id)).To(ConsistOf(names(choices)))
		return id, r.h.Results()[before:]
	}
	read := func(path string) studiotest.ToolStep {
		return studiotest.ToolStep{Tool: "read_file", Args: `{"path":"` + path + `"}`}
	}

	It("lists the tools of an agent with a folder and makes no chat or folder for it", func() {
		ag := folderAgent()
		folders := chatFolders()
		got, err := r.svc.AddonRunTools(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(names(got)).To(ContainElement("read_file"))
		Expect(chats()).To(BeEmpty())
		Expect(chatFolders()).To(Equal(folders))
	})

	It("keeps a run of an agent with a folder inside it, as a chat of the agent", func() {
		ag := folderAgent()
		id, res := runAll(ag, read("a.txt"), read("/Other/secret.txt"))
		Expect(res).To(HaveLen(2))
		Expect(res[0].Err).NotTo(HaveOccurred())
		Expect(res[0].Out).To(ContainSubstring("inside notes"))
		Expect(res[1].Err).To(HaveOccurred())
		a := r.actor(id)
		Expect(r.stat(a, "/Other/secret.txt")).NotTo(Succeed())
		Expect(r.write(a, "/Notes/b.txt")).NotTo(Succeed(), "the folder is read only")

		got, err := r.svc.AddonRunEffectiveTools(ctx, alice, dlg, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(slices.ContainsFunc(got, func(t studio.AddonRunEffectiveTool) bool { return t.Name == "read_file" })).To(BeTrue())
	})

	It("lists and runs a project agent inside its project", func() {
		p := r.project("Acme")
		ag := r.agentOf(p, "Of the project")
		id, res := runAll(ag, read("a.txt"), read("/Other/secret.txt"))
		Expect(res).To(HaveLen(2))
		Expect(res[0].Out).To(ContainSubstring("inside " + p.Slug))
		Expect(res[1].Err).To(HaveOccurred())
		Expect(r.stat(r.actor(id), "/Other/secret.txt")).NotTo(Succeed())
	})

	It("lists and runs an agent that has no files", func() {
		ag, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "No files", Model: "m", BuiltinsOff: []string{"files"}})
		Expect(err).NotTo(HaveOccurred())
		id, _ := runAll(ag)
		Expect(r.h.ToolNames(id)).NotTo(ContainElement("read_file"))
		Expect(r.stat(r.actor(id), "/Other/secret.txt")).NotTo(Succeed())
	})

	It("calls a reading tool of an agent with a folder without making a chat or folder", func() {
		const find = "addon__crm__find"
		ag, err := r.svc.SaveAgentWithFolder(ctx, alice, agents.Agent{Name: "Reader", Model: "m", Addons: []string{"crm"}},
			&studio.AgentFolderWrite{Path: "/Notes", Mode: agents.FolderRead})
		Expect(err).NotTo(HaveOccurred())
		choices, err := r.svc.AddonRunTools(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		mu.Lock()
		policy = studio.AddonRunPolicy{AddonID: "notes", AgentID: ag.ID, Acts: choices.Acts, Tools: choices.Tools}
		mu.Unlock()
		folders := chatFolders()

		out, failed, err := r.svc.CallAddonTool(ctx, alice, dlg, ag.ID, find, json.RawMessage(`{}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(failed).To(BeFalse())
		Expect(out).To(ContainSubstring("result of " + find))
		// A file tool is not known to only read, so the folder is not reached.
		_, _, err = r.svc.CallAddonTool(ctx, alice, dlg, ag.ID, "read_file", json.RawMessage(`{"path":"a.txt"}`))
		Expect(err).To(MatchError(studio.ErrAddonToolWrites))
		Expect(chats()).To(BeEmpty())
		Expect(chatFolders()).To(Equal(folders))

		Expect(r.sh.files.Store().Delete(ctx, r.user, r.home+"/Notes")).To(Succeed())
		_, _, err = r.svc.CallAddonTool(ctx, alice, dlg, ag.ID, find, json.RawMessage(`{}`))
		Expect(err).To(MatchError(studio.ErrAgentFolderMissing))
		Expect(addons.calls).To(HaveLen(1))
	})

	It("says who serves an add-on tool and which host tools read the person's own data", func() {
		list := func(ag agents.Agent) map[string]studio.AddonRunTool {
			GinkgoHelper()
			saved, err := r.svc.SaveAgent(ctx, alice, ag)
			Expect(err).NotTo(HaveOccurred())
			got, err := r.svc.AddonRunTools(ctx, alice, saved.ID)
			Expect(err).NotTo(HaveOccurred())
			out := map[string]studio.AddonRunTool{}
			for _, t := range got.Tools {
				out[t.Name] = t
			}
			return out
		}
		Expect(r.svc.Files().SyncBuiltin(ctx, builtinskills.FS())).To(Succeed())
		got := list(agents.Agent{Name: "Lister", Model: "m", Addons: []string{"crm"}, Builtins: []string{"saved_agents"}, Skills: []string{"writing-skills"}})
		Expect(got).To(HaveKey("addon__crm__find"))
		Expect(got["addon__crm__find"].Addon).To(Equal("crm"))
		Expect(got).To(HaveKey("list_agents"))
		Expect(got["list_agents"].Personal).To(BeTrue())
		Expect(got["list_agents"].Addon).To(BeEmpty())
		// A built-in skill is no data of the person; one they wrote is.
		Expect(got).To(HaveKey("load_skill"))
		Expect(got["load_skill"].Personal).To(BeFalse())
		writeSkill(r.svc.Files(), alice, "/.skills/diary/SKILL.md", "diary", "my diary rules")
		got = list(agents.Agent{Name: "Diarist", Model: "m", Skills: []string{"diary"}})
		Expect(got).To(HaveKey("load_skill"))
		Expect(got["load_skill"].Personal).To(BeTrue())
	})

	It("still refuses to list an agent whose folder is gone, never giving it the home", func() {
		ag := folderAgent()
		Expect(r.sh.files.Store().Delete(ctx, r.user, r.home+"/Notes")).To(Succeed())
		_, err := r.svc.AddonRunTools(ctx, alice, ag.ID)
		Expect(err).To(MatchError(studio.ErrAgentFolderMissing))
	})
})
