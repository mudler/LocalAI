package studio_test

import (
	"context"
	"io"
	"regexp"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

var _ = Describe("tool files: the files a connector tool returns", func() {
	ctx := context.Background()
	const dlg = "dlg_aaaaaaaaaaaaaaaaaaaa"
	const saved = `(?m)^Files saved:\n(/workspace/\S.*/tool-files/[0-9a-f]{8}/build\.log)$`

	search := func(workspace.Actor, string) []studiotest.ToolStep {
		return []studiotest.ToolStep{{Tool: "doc_search", Args: `{}`}, {Say: "ok"}}
	}
	connectors := func() *fakeMCPConnectors {
		fc := newFakeMCPConnectors()
		fc.out = "the run finished"
		fc.files = []mcpconns.File{{Name: "build.log", MIMEType: "text/plain", Data: []byte("line one\n")}}
		return fc
	}
	rig := func(script func(workspace.Actor, string) []studiotest.ToolStep, fc *fakeMCPConnectors, opt func(*studio.Deps)) (*mcpConnRig, *files.Service) {
		f := newFiles()
		return newMCPConnRigWith(script, fc, func(d *studio.Deps) {
			d.Files = f
			if opt != nil {
				opt(d)
			}
		}), f
	}
	result := func(r *mcpConnRig, id string) string {
		res := r.h.ResultsFor("doc_search")
		ExpectWithOffset(1, res).To(HaveLen(1), "results = %+v", res)
		ExpectWithOffset(1, res[0].Err).NotTo(HaveOccurred())
		return res[0].Out
	}
	// read reads the file at a path of the home, in the workspace.
	read := func(f *files.Service, rel string) string {
		rc, _, err := f.Store().Open(ctx, files.UserActor(alice), session.HomePath(alice)+rel)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		defer func() { _ = rc.Close() }()
		data, err := io.ReadAll(rc)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		return string(data)
	}
	// homeFolder is the chat's folder as a path of the home.
	homeFolder := func(r *mcpConnRig, id string) string {
		cf, err := r.svc.ChatFiles(ctx, alice, id)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, cf.Folder).To(HavePrefix("/workspace/home/Chats/"))
		return strings.TrimSuffix(strings.TrimPrefix(cf.Folder, "/workspace/home"), "/")
	}
	savedPath := func(out string) string {
		m := regexp.MustCompile(saved).FindStringSubmatch(out)
		ExpectWithOffset(1, m).NotTo(BeNil(), "no saved path in %q", out)
		return m[1]
	}

	It("saves them in the chat's work folder and shows the model their paths", func() {
		r, f := rig(search, connectors(), nil)
		id := create(r.svc, alice)
		r.turn(id, "hi")
		out := result(r, id)
		Expect(out).To(HavePrefix("the run finished\nFiles saved:\n"))
		p := savedPath(out)
		Expect(p).To(MatchRegexp(`^/workspace/home/Chats/[^/]+/work/tool-files/`))
		Expect(read(f, strings.TrimPrefix(p, "/workspace/home"))).To(Equal("line one\n"))
	})

	It("gives a scoped chat a path in its chat folder", func() {
		r, f := rig(search, connectors(), nil)
		Expect(f.EnsureHome(ctx, alice)).To(Succeed())
		n, err := f.Store().Mkdir(ctx, f.Actor(alice), session.HomePath(alice)+"/Acme")
		Expect(err).NotTo(HaveOccurred())
		r.save(agents.Agent{ID: "ag", Name: "A", MCPServers: []string{"connector:c1"},
			Folders: []agents.AgentFolder{{Node: n.ID, Mode: agents.FolderWrite}}})
		id := r.chatWith("ag")
		r.turn(id, "hi")
		p := savedPath(result(r, id))
		Expect(p).To(HavePrefix("/workspace/chat/work/tool-files/"))
		Expect(read(f, homeFolder(r, id)+strings.TrimPrefix(p, "/workspace/chat"))).To(Equal("line one\n"))
	})

	It("saves the files of a sub-agent's call in its parent's work folder", func() {
		r, f := rig(func(_ workspace.Actor, text string) []studiotest.ToolStep {
			if text == "go" {
				return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"look"}`}, {Say: "ok"}}
			}
			return search(workspace.Actor{}, text)
		}, connectors(), nil)
		id := create(r.svc, alice)
		r.turn(id, "go")
		children := childrenOf(r.svc, alice, id)
		Expect(children).To(HaveLen(1))
		p := savedPath(result(r, children[0].ID))
		Expect(p).To(HavePrefix("/workspace/home" + homeFolder(r, id) + "/work/tool-files/"))
		Expect(read(f, strings.TrimPrefix(p, "/workspace/home"))).To(Equal("line one\n"))
	})

	It("says that they were not saved in a chat with no work folder", func() {
		fc := connectors()
		r := newMCPConnRig(search, fc)
		id := create(r.svc, alice)
		r.turn(id, "hi")
		Expect(result(r, id)).To(Equal("the run finished\nThe files were not saved: this chat has no work folder."))
	})

	It("cuts a long text and still shows the paths", func() {
		fc := connectors()
		fc.out = strings.Repeat("x", 2*session.MaxOutput)
		r, _ := rig(search, fc, nil)
		id := create(r.svc, alice)
		r.turn(id, "hi")
		out := result(r, id)
		Expect(out).To(ContainSubstring("x\n[output cut]\nFiles saved:\n"))
		Expect(len(out)).To(BeNumerically("<=", session.MaxOutput))
		savedPath(out)
	})

	It("names a file that could not be written, saves the others and does not fail the call", func() {
		fc := connectors()
		fc.files = append([]mcpconns.File{{Name: strings.Repeat("n", 300), Data: []byte("a")}}, fc.files...)
		r, _ := rig(search, fc, nil)
		id := create(r.svc, alice)
		r.turn(id, "hi")
		out := result(r, id)
		Expect(out).To(ContainSubstring("The file " + strings.Repeat("n", 300) + " was not saved."))
		savedPath(out)
	})

	It("saves them in a run that an add-on started", func() {
		var mu sync.Mutex
		var policy studio.AddonRunPolicy
		r, f := rig(search, connectors(), func(d *studio.Deps) {
			d.AddonRunPolicy = func(_ context.Context, owner, id, _ string) (studio.AddonRunPolicy, bool, error) {
				mu.Lock()
				defer mu.Unlock()
				return policy, owner == alice && id == dlg, nil
			}
		})
		ag, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "R", Model: "m", Instructions: "Do it.",
			MCPServers: []string{"connector:c1"}, Builtins: []string{"act.spend"}})
		Expect(err).NotTo(HaveOccurred())
		choices, err := r.svc.AddonRunTools(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		pol := studio.AddonRunPolicy{AddonID: "notes", AgentID: ag.ID, Acts: choices.Acts}
		for _, t := range choices.Tools {
			if t.Name == "doc_search" {
				pol.Tools = append(pol.Tools, t)
			}
		}
		mu.Lock()
		policy = pol
		mu.Unlock()
		id, err := r.svc.StartAddonRun(ctx, alice, studio.AddonRunInput{Delegation: dlg, AddonID: "notes", AddonName: "Notes", AgentID: ag.ID, Input: "look"})
		Expect(err).NotTo(HaveOccurred())
		idle(r.svc, alice, id)
		p := savedPath(result(r, id))
		Expect(read(f, strings.TrimPrefix(p, "/workspace/home"))).To(Equal("line one\n"))
	})

	It("writes nothing for a request that keeps no content", func() {
		r, f := rig(search, connectors(), nil)
		id := create(r.svc, alice)
		r.turn(id, "hi") // the chat now has a folder
		zero := privacy.WithLevel(ctx, privacy.ZeroRetention)
		a := files.UserActor(alice)
		a.ChatID = id
		got := r.svc.SaveToolFilesForTest(zero, a, []mcpconns.File{{Name: "secret.txt", Data: []byte("s")}})
		Expect(got).To(Equal("The files were not saved: this chat keeps no files."))
		dirs, err := f.Store().List(ctx, files.UserActor(alice), session.HomePath(alice)+homeFolder(r, id)+"/work/tool-files")
		Expect(err).NotTo(HaveOccurred())
		Expect(dirs).To(HaveLen(1), "only the directory of the first turn")
	})
})
