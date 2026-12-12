package studio_test

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/loops"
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

	// written says whether the user has any file of a connector tool.
	written := func(f *files.Service) bool {
		chats, err := f.Store().List(ctx, files.UserActor(alice), session.ChatsPath(alice))
		if errors.Is(err, workspace.ErrNotFound) {
			return false
		}
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		for _, c := range chats {
			if _, err := f.Store().Stat(ctx, files.UserActor(alice), c.Path+"/work/tool-files"); err == nil {
				return true
			}
		}
		return false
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

	const noFolder = "the run finished\nThe files were not saved: this chat has no work folder."

	It("says that they were not saved where there are no files", func() {
		r := newMCPConnRig(search, connectors())
		id := create(r.svc, alice)
		r.turn(id, "hi")
		Expect(result(r, id)).To(Equal(noFolder))
	})

	It("saves nothing when the work folder of chats is off", func() {
		r, f := rig(search, connectors(), func(d *studio.Deps) { d.WorkFolderOn = func() bool { return false } })
		id := create(r.svc, alice)
		r.turn(id, "hi")
		Expect(result(r, id)).To(Equal(noFolder))
		Expect(written(f)).To(BeFalse())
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

	// addonRun starts a run for an add-on of an agent with the act grants in
	// acts, allowed to call doc_search, and waits for its turn.
	addonRun := func(acts []string) (*mcpConnRig, *files.Service, string) {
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
			MCPServers: []string{"connector:c1"}, Builtins: acts})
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
		return r, f, id
	}
	It("saves them in a run that an add-on started", func() {
		r, f, id := addonRun([]string{"act.spend"})
		p := savedPath(result(r, id))
		Expect(read(f, strings.TrimPrefix(p, "/workspace/home"))).To(Equal("line one\n"))
	})

	It("writes nothing in a run that may not call the tool", func() {
		r, f, id := addonRun(nil)
		Expect(result(r, id)).NotTo(ContainSubstring("Files saved:"))
		Expect(r.fc.calls).To(BeEmpty())
		Expect(written(f)).To(BeFalse())
	})

	It("saves them for an agent with no file tools", func() {
		r, f := rig(search, connectors(), nil)
		r.save(agents.Agent{ID: "ag", Name: "A", MCPServers: []string{"connector:c1"}, BuiltinsOff: []string{builtins.GroupFiles}})
		id := r.chatWith("ag")
		r.turn(id, "hi")
		p := savedPath(result(r, id))
		Expect(p).To(HavePrefix("/workspace/chat/work/tool-files/"))
		Expect(read(f, homeFolder(r, id)+strings.TrimPrefix(p, "/workspace/chat"))).To(Equal("line one\n"))
	})

	It("saves them on the first turn of a chat with the file tools off", func() {
		r, f := rig(search, connectors(), nil)
		rec, err := r.svc.Create(ctx, alice, studio.CreateInput{Model: "m", Switches: studio.Switches{BuiltinsOff: []string{builtins.GroupFiles}}})
		Expect(err).NotTo(HaveOccurred())
		r.turn(rec.ID, "hi")
		Expect(r.h.ToolNames(rec.ID)).NotTo(ContainElement("write_file"))
		p := savedPath(result(r, rec.ID))
		Expect(p).To(HavePrefix("/workspace/home" + homeFolder(r, rec.ID) + "/work/tool-files/"))
		Expect(read(f, strings.TrimPrefix(p, "/workspace/home"))).To(Equal("line one\n"))
	})

	It("never writes in the read-only folder of an agent", func() {
		r, f := rig(search, connectors(), nil)
		Expect(f.EnsureHome(ctx, alice)).To(Succeed())
		n, err := f.Store().Mkdir(ctx, f.Actor(alice), session.HomePath(alice)+"/Acme")
		Expect(err).NotTo(HaveOccurred())
		r.save(agents.Agent{ID: "ag", Name: "A", MCPServers: []string{"connector:c1"},
			Folders: []agents.AgentFolder{{Node: n.ID, Mode: agents.FolderRead}}})
		id := r.chatWith("ag")
		r.turn(id, "hi")
		Expect(savedPath(result(r, id))).To(HavePrefix("/workspace/chat/work/tool-files/"))
		inside, err := f.Store().List(ctx, files.UserActor(alice), n.Path)
		Expect(err).NotTo(HaveOccurred())
		Expect(inside).To(BeEmpty())
	})

	It("saves nothing for a check of a wait, and wakes it only when a file changes", func() {
		f := newFiles()
		fc := connectors()
		r := newLoopRig(armScript(`{"tool":"doc_search","arguments":{},"every":"1m","timeout":"10m",`+waitThen+`}`),
			studio.LoopOptions{}, func(d *studio.Deps) { d.Files, d.Connectors = f, fc })
		chat := create(r.svc, alice)
		sent(r.svc, alice, chat, "arm")
		idle(r.svc, alice, chat)
		list, err := r.host.List(ctx, alice, chat)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		id := list[0].ID
		tick := func(d time.Duration) {
			r.sh.clock.Advance(d)
			r.pass()
		}
		r.pass() // the baseline
		for range 3 {
			tick(time.Minute)
		}
		Expect(fc.calls).To(HaveLen(4), "the wait did not poll the tool")
		Expect(r.h.Sent(chat)).To(HaveLen(1), "an unchanged result woke the model")
		Expect(written(f)).To(BeFalse())
		fc.files = []mcpconns.File{{Name: "build.log", Data: []byte("line two\n")}}
		tick(time.Minute) // the check finds the change
		tick(time.Second) // the next pass runs the model
		r.settled(id)
		Expect(r.h.Sent(chat)).To(HaveLen(2))
		Expect(r.get(id).State).To(Equal(loops.StateEnded))
		Expect(written(f)).To(BeFalse())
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

	// chatRevs lists the revisions that the home's history records for a chat.
	chatRevs := func(f *files.Service, chat string) []int64 {
		sets, err := f.Store().History(ctx, files.UserActor(alice), workspace.HistoryQuery{Path: session.HomePath(alice), ChatID: chat})
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		var revs []int64
		for _, cs := range sets {
			revs = append(revs, cs.Rev)
		}
		return revs
	}
	// cardFiles lists the files on the cards of the tool calls of a chat.
	cardFiles := func(r *mcpConnRig, id string) []session.ToolFile {
		var out []session.ToolFile
		for _, e := range toolEntries(r.svc, alice, id) {
			if e.Card != nil {
				out = append(out, e.Card.Files...)
			}
		}
		return out
	}

	It("records them as made by a tool of the chat", func() {
		r, f := rig(search, connectors(), nil)
		id := create(r.svc, alice)
		r.turn(id, "hi")
		p := strings.TrimPrefix(savedPath(result(r, id)), "/workspace/home")

		got := chatFiles(r.svc, alice, id)["build.log"]
		Expect(got.Origin).To(Equal(session.FileFromTool))
		Expect(got.Changed).To(BeFalse())
		Expect(got.Turn).To(Equal(1))
		card := cardFiles(r, id)
		Expect(card).To(HaveLen(1))
		Expect(card[0].Path).To(Equal(p))
		Expect(card[0].Op).To(Equal(session.ToolFileCreated))
		Expect(chatRevs(f, id)).To(Equal([]int64{card[0].Rev}))

		r.turn(id, "again")
		told := r.h.TurnPrompt(id) + strings.Join(r.h.SentRaw(id), "\n")
		Expect(told).To(MatchRegexp(`build\.log \([^)]*\) created by you`))
		Expect(told).NotTo(ContainSubstring("uploaded by the user"))
	})

	It("records them as made by a tool in a scoped chat", func() {
		r, f := rig(search, connectors(), nil)
		Expect(f.EnsureHome(ctx, alice)).To(Succeed())
		n, err := f.Store().Mkdir(ctx, f.Actor(alice), session.HomePath(alice)+"/Acme")
		Expect(err).NotTo(HaveOccurred())
		r.save(agents.Agent{ID: "ag", Name: "A", MCPServers: []string{"connector:c1"},
			Folders: []agents.AgentFolder{{Node: n.ID, Mode: agents.FolderRead}}})
		id := r.chatWith("ag")
		r.turn(id, "hi")
		Expect(chatFiles(r.svc, alice, id)["build.log"].Origin).To(Equal(session.FileFromTool))
		Expect(cardFiles(r, id)).To(HaveLen(1))
	})

	It("records the files of a sub-agent's call as the parent's", func() {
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
		child := children[0].ID

		Expect(chatFiles(r.svc, alice, id)["build.log"].Origin).To(Equal(session.FileFromTool))
		card := cardFiles(r, child)
		Expect(card).To(HaveLen(1))
		Expect(chatRevs(f, id)).To(ContainElement(card[0].Rev))
		Expect(chatRevs(f, child)).NotTo(ContainElement(card[0].Rev))
	})

	It("removes one file, and only it, when its change is undone", func() {
		fc := connectors()
		fc.files = append(fc.files, mcpconns.File{Name: "other.txt", Data: []byte("o")})
		r, f := rig(func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Tool: "doc_search", Args: `{}`}, {Tool: "doc_search", Args: `{}`}, {Say: "ok"}}
		}, fc, nil)
		id := create(r.svc, alice)
		r.turn(id, "hi")
		card := cardFiles(r, id)
		Expect(card).To(HaveLen(4))
		for i, file := range card {
			_, conflicts, err := f.Store().Undo(ctx, files.UserActor(alice), file.Rev, workspace.UndoOptions{})
			Expect(err).NotTo(HaveOccurred(), "undo of %s: %+v", file.Path, conflicts)
			cf, err := r.svc.ChatFiles(ctx, alice, id)
			Expect(err).NotTo(HaveOccurred())
			Expect(cf.Files).To(HaveLen(len(card) - i - 1))
		}
	})

	It("keeps the files of a turn that is answered again", func() {
		r, _ := rig(search, connectors(), nil)
		id := create(r.svc, alice)
		r.turn(id, "hi")
		_, err := r.svc.Regenerate(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		idle(r.svc, alice, id)
		cf, err := r.svc.ChatFiles(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(cf.Files).To(HaveLen(2), "the file of the removed answer stays, next to the new one")
		for _, file := range cf.Files {
			Expect(file.Origin).To(Equal(session.FileFromTool))
		}
	})
})
