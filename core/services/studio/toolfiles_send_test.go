package studio_test

import (
	"context"
	"path"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

var _ = Describe("tool files in a connector chat", func() {
	ctx := context.Background()
	var (
		sh   *shared
		bot  *scriptedBot
		mu   sync.Mutex
		plan map[string][]studiotest.ToolStep
	)
	BeforeEach(func() {
		sh, bot = newShared(), newScriptedBot()
		plan = map[string][]studiotest.ToolStep{}
		fc := newFakeMCPConnectors()
		fc.files = []mcpconns.File{{Name: "build.log", MIMEType: "text/plain", Data: []byte("line one\n")}}
		sh.deps = func(d *studio.Deps) { d.Connectors = fc }
	})
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		mu.Lock()
		defer mu.Unlock()
		for k, s := range plan {
			if strings.HasSuffix(text, k) {
				return s
			}
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}
	search := studiotest.ToolStep{Tool: "doc_search", Args: `{}`}
	telegram := func() *connRig {
		r := newConnRig(sh, connStore(), bot, script, nil)
		ag, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Support", Model: "m", MCPServers: []string{"connector:c1"}})
		Expect(err).NotTo(HaveOccurred())
		r.agent = ag
		r.bind(studio.ConnectorInput{Allow: []string{"11"}, Reply: connectors.ReplyOff})
		return r
	}
	ask := func(id int, text string) { bot.say(id, 11, "Ada", "ada", text) }
	answered := func(n int) { waitFor("the answer", func() bool { return len(bot.answers()) >= n }) }
	quiet := func(n int) {
		GinkgoHelper()
		answered(n)
		time.Sleep(500 * time.Millisecond)
		Expect(bot.answers()).To(HaveLen(n), "no note follows the answer")
	}
	names := func() []string {
		var out []string
		for _, f := range bot.sentFiles() {
			out = append(out, f.Name)
		}
		return out
	}
	// saved waits for the file of the tool in the chat of the bot and returns
	// the path the model was given.
	saved := func(r *connRig) string {
		var p string
		waitFor("the saved file", func() bool {
			res := r.h.ResultsFor("doc_search")
			if len(res) == 0 {
				return false
			}
			_, rest, ok := strings.Cut(res[0].Out, "Files saved:\n")
			p = strings.TrimSpace(rest)
			return ok
		})
		return p
	}
	// then runs a turn that calls the tool and, when it has the file's path,
	// the step that next makes of it.
	then := func(r *connRig, next func(path string) studiotest.ToolStep) {
		gate := make(chan struct{})
		steps := []studiotest.ToolStep{search, {Block: gate}, {}, {Say: "Done."}}
		mu.Lock()
		plan["go"] = steps
		mu.Unlock()
		ask(1, "go")
		steps[2] = next(saved(r))
		close(gate)
	}

	It("sends nothing and names nothing when a tool returns a file", func() {
		plan["go"] = []studiotest.ToolStep{search, {Say: "The run finished."}}
		r := telegram()
		ask(1, "go")
		saved(r)
		quiet(1)
		Expect(bot.sentFiles()).To(BeEmpty())
	})

	It("still sends what the agent writes itself in that turn", func() {
		plan["go"] = []studiotest.ToolStep{search, write("/out/report.csv", "a,b"),
			write("/out/build.log", "mine"), {Say: "Made."}}
		telegram()
		ask(1, "go")
		quiet(1)
		Expect(names()).To(ConsistOf("report.csv", "build.log"))
	})

	It("sends the file when the agent attaches it", func() {
		r := telegram()
		then(r, attach)
		quiet(1)
		Expect(names()).To(Equal([]string{"build.log"}))
		Expect(string(bot.sentFiles()[0].Data)).To(Equal("line one\n"))
	})

	It("sends the file once the agent has changed it", func() {
		r := telegram()
		then(r, func(p string) studiotest.ToolStep { return write(p, "my summary") })
		quiet(1)
		Expect(names()).To(Equal([]string{"build.log"}))
		Expect(string(bot.sentFiles()[0].Data)).To(Equal("my summary"))
	})

	It("does not send a file that the agent only moves", func() {
		r := telegram()
		then(r, func(p string) studiotest.ToolStep {
			return studiotest.ToolStep{Tool: "move_file", Args: `{"from":"` + p + `","to":"/out/kept.log"}`}
		})
		quiet(1)
		Expect(r.h.ResultsFor("move_file")[0].Err).NotTo(HaveOccurred())
		Expect(bot.sentFiles()).To(BeEmpty())
	})

	// command runs a turn that calls the tool and then, while it runs, commits
	// what a command of the chat's shell would: the files of write and the
	// removal of remove, both named from the folder of the tool's file.
	command := func(r *connRig, write func(dir string) map[string]string, remove func(dir string) []string) {
		GinkgoHelper()
		gate := make(chan struct{})
		mu.Lock()
		plan["go"] = []studiotest.ToolStep{search, {Block: gate}, {Say: "Done."}}
		mu.Unlock()
		ask(1, "go")
		dir := path.Dir(strings.TrimPrefix(saved(r), "/workspace/home"))
		var rm []string
		if remove != nil {
			rm = remove(dir)
		}
		saveAsCommand(sh.files, alice, r.h.ResultsFor("doc_search")[0].Chat, write(dir), rm...)
		close(gate)
	}

	It("does not send a file that a command moves with its folder", func() {
		r := telegram()
		command(r, func(dir string) map[string]string {
			return map[string]string{path.Dir(path.Dir(dir)) + "/x/build.log": "line one\n", "/out/mine.csv": "a,b"}
		}, func(dir string) []string { return []string{path.Dir(dir)} })
		quiet(1)
		Expect(names()).To(Equal([]string{"mine.csv"}))
	})

	It("does not send a file that a command moves over another one", func() {
		r := telegram()
		command(r, func(string) map[string]string { return map[string]string{"/out/report.log": "line one\n"} },
			func(dir string) []string { return []string{dir + "/build.log"} })
		quiet(1)
		Expect(bot.sentFiles()).To(BeEmpty())
	})

	It("sends the copy that a command makes, as any file the agent makes", func() {
		r := telegram()
		command(r, func(string) map[string]string { return map[string]string{"/out/copy.log": "line one\n"} }, nil)
		quiet(1)
		Expect(names()).To(Equal([]string{"copy.log"}))
	})

	It("sends nothing for the file of a sub-agent's call", func() {
		plan["go"] = []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"look"}`}, {Say: "Looked."}}
		plan["look"] = []studiotest.ToolStep{search, {Say: "found"}}
		r := telegram()
		ask(1, "go")
		saved(r)
		quiet(1)
		Expect(bot.sentFiles()).To(BeEmpty())
	})

	Describe("of a handover worker", func() {
		const task = "research the thing"
		run := func(work func(r *handoverRig) []studiotest.ToolStep) (*handoverRig, handover.Job) {
			hs, err := handover.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			plan["go"] = []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"agent":"Researcher","task":"` + task + `"}`}, {Say: "handed"}}
			r := newHandoverRig(sh, connStore(), hs, script)
			all, err := r.svc.Agents(ctx, alice)
			Expect(err).NotTo(HaveOccurred())
			for _, ag := range all {
				if ag.Name == "Researcher" {
					ag.MCPServers = []string{"connector:c1"}
					_, err = r.svc.SaveAgent(ctx, alice, ag)
					Expect(err).NotTo(HaveOccurred())
				}
			}
			mu.Lock()
			plan[task] = work(r)
			mu.Unlock()
			parent := r.message(11, "go")
			r.drive(parent)
			waitFor("the notices", func() bool {
				Expect(r.handoff.Pass(ctx)).To(Succeed())
				for _, n := range r.job(parent).Notices {
					if n.Sent.IsZero() {
						return false
					}
				}
				return true
			})
			return r, r.job(parent)
		}

		It("sends no file that a tool returned to the worker", func() {
			r, j := run(func(*handoverRig) []studiotest.ToolStep {
				return []studiotest.ToolStep{search, {Say: "all done"}}
			})
			Expect(r.h.ResultsFor("doc_search")[0].Out).To(ContainSubstring("Files saved:"))
			Expect(j.Files).To(BeEmpty())
			Expect(j.Notices).To(HaveLen(1))
			Expect(r.bot.sentFiles()).To(BeEmpty())
			Expect(strings.Join(r.bot.answers(), "\n")).NotTo(ContainSubstring("build.log"))
		})

		for _, c := range []struct {
			does, tool string
			sends      []string
		}{
			{"attaches", "attach_file", []string{"build.log"}},
			{"only moves", "move_file", nil},
		} {
			It("follows the worker that "+c.does+" the file", func() {
				gate := make(chan struct{})
				steps := []studiotest.ToolStep{search, {Block: gate}, {}, {Say: "all done"}}
				r, _ := run(func(r *handoverRig) []studiotest.ToolStep {
					go func() {
						defer GinkgoRecover()
						p := saved(r.connRig)
						steps[2] = attach(p)
						if c.tool == "move_file" {
							steps[2] = studiotest.ToolStep{Tool: c.tool, Args: `{"from":"` + p + `","to":"/out/kept.log"}`}
						}
						close(gate)
					}()
					return steps
				})
				res := r.h.ResultsFor(c.tool)
				Expect(res).To(HaveLen(1))
				Expect(res[0].Err).NotTo(HaveOccurred())
				var sent []string
				for _, f := range r.bot.sentFiles() {
					sent = append(sent, f.Name)
				}
				Expect(sent).To(Equal(c.sends))
			})
		}
	})
})
