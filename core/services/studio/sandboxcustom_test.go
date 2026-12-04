package studio_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
)

var goImage = "registry.example/team/go@sha256:" + strings.Repeat("a", 64)

func goProfile() sandboxpolicy.CustomProfile {
	return sandboxpolicy.CustomProfile{ID: "golang", Title: "Go", Description: "Base plus Go.", Image: goImage,
		CPUs: 4, MemoryMiB: 4096, DiskMiB: 8192, Tools: []string{"go"}}
}

// customList is the owner's list as a test sets it, or its read error.
type customList struct {
	mu   sync.Mutex
	list []sandboxpolicy.CustomProfile
	err  error
}

func (c *customList) set(err error, list ...sandboxpolicy.CustomProfile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list, c.err = list, err
}

func (c *customList) read(context.Context) ([]sandboxpolicy.CustomProfile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.list, c.err
}

// preparedCalls records the options the context of PrepareProfile carries.
type preparedCalls struct {
	*profileAddons
	calls *[]contract.ExecutionCall
	with  *[]bool
}

func (p preparedCalls) PrepareProfile(ctx context.Context, user, conv, addon, profile string) error {
	c, ok := contract.ExecutionCallFrom(ctx)
	*p.calls, *p.with = append(*p.calls, c), append(*p.with, ok)
	return p.profileAddons.PrepareProfile(ctx, user, conv, addon, profile)
}

var _ = Describe("custom sandbox profiles", func() {
	var (
		ctx    context.Context
		owner  *customList
		calls  []contract.ExecutionCall
		withEx []bool
	)
	BeforeEach(func() {
		ctx = context.Background()
		owner = &customList{}
		owner.set(nil, goProfile())
		calls, withEx = nil, nil
	})

	rig := func(declares bool, script func(workspace.Actor, string) []studiotest.ToolStep) *profileRig {
		return newProfileRigWith(script, func(r *profileRig, d *studio.Deps) {
			// One definition is shared by every user of the fake.
			r.fa.tools[alice][0].Execution.CustomProfiles = declares
			d.SandboxCustomProfiles = owner.read
			d.AddonTools = preparedCalls{profileAddons: r.fa, calls: &calls, with: &withEx}
		})
	}
	ids := func(list []studio.SandboxProfileInfo) (out []string) {
		for _, p := range list {
			out = append(out, p.ID)
		}
		return out
	}
	pick := func(r *profileRig, id, profile string) {
		GinkgoHelper()
		Expect(r.svc.SetSandboxProfile(ctx, alice, id, profile)).To(Succeed())
	}

	It("lists the custom profile after the shipped ones, without its image", func() {
		r := rig(true, nil)
		_, list, _, err := r.svc.SandboxProfileChoices(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(list)).To(Equal([]string{"base", "media", "heavy", "golang"}))
		Expect(list[3].Tools).To(Equal([]string{"python3 (pandas)", "jq", "go"}))
		Expect(list[3].MemoryMiB).To(Equal(4096))
		raw, err := json.Marshal(list)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).NotTo(ContainSubstring("sha256:"))
	})

	It("sends the definition with the merged tools and no pin", func() {
		r := rig(true, nil)
		r.setPolicy(sandboxpolicy.Policy{PinPrevious: []string{"golang"}})
		id := create(r.svc, alice)
		pick(r, id, "golang")
		prompt := turnPrompt(r.svc, r.h, id)
		Expect(prompt).To(ContainSubstring("The sandbox profile is golang. It has: python3 (pandas), jq, go."))
		Expect(prompt).NotTo(ContainSubstring("sha256:"))
		Expect(r.h.LastToolDescription("bash")).To(ContainSubstring("Sandbox profile golang:"))
		Expect(r.h.LastToolDescription("bash")).NotTo(ContainSubstring("sha256:"))
		Expect(withoutWorkDir(r.fa.lastOpts())).To(Equal(contract.ExecutionCall{Profile: "golang", Custom: r.fa.lastOpts().Custom}))
		Expect(r.fa.lastOpts().Custom).To(Equal(&contract.CustomProfiles{Live: []string{"golang"}, Selected: &contract.ImageProfile{
			ID: "golang", Title: "Go", Image: goImage, CPUs: 4, MemoryMiB: 4096, DiskMiB: 8192, Tools: []string{"python3", "jq", "go"}}}))
	})

	It("sends the live IDs and no definition for a shipped profile", func() {
		r := rig(true, nil)
		id := create(r.svc, alice)
		r.run(alice, id)
		Expect(r.fa.lastOpts().Custom).To(Equal(&contract.CustomProfiles{Live: []string{"golang"}}))
	})

	It("sends an empty live list when there is no custom profile, so the add-on drops old ones", func() {
		owner.set(nil)
		r := rig(true, nil)
		id := create(r.svc, alice)
		r.run(alice, id)
		raw, err := json.Marshal(r.fa.lastOpts())
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(`"custom":{"live":[]}`))
	})

	It("denies a restricted custom profile", func() {
		r := rig(true, nil)
		r.setPolicy(sandboxpolicy.Policy{Default: "golang", Access: map[string]sandboxpolicy.Access{"golang": {Roles: []string{"admin"}}}})
		id := create(r.svc, alice)
		Expect(r.svc.SetSandboxProfile(ctx, alice, id, "golang")).To(MatchError(studio.ErrSandboxProfileNotAllowed))
		r.run(alice, id)
		Expect(r.fa.lastOpts().Profile).To(Equal("base"))
		Expect(r.fa.lastOpts().Custom.Selected).To(BeNil())
	})

	It("is used by an agent that names it", func() {
		r := rig(true, nil)
		ag, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Gopher", Model: "m", Addons: []string{"sandbox"}, SandboxProfile: "golang"})
		Expect(err).NotTo(HaveOccurred())
		rec, err := r.svc.Create(ctx, alice, studio.CreateInput{Model: "m", AgentID: ag.ID})
		Expect(err).NotTo(HaveOccurred())
		r.run(alice, rec.ID)
		Expect(r.fa.lastOpts().Profile).To(Equal("golang"))
		Expect(r.fa.lastOpts().Custom.Selected).NotTo(BeNil())
	})

	It("falls back as for an unknown profile once it is removed", func() {
		r := rig(true, nil)
		id := create(r.svc, alice)
		pick(r, id, "golang")
		owner.set(nil)
		r.run(alice, id)
		Expect(r.fa.lastOpts().Profile).To(Equal("media"))
		Expect(r.fa.lastOpts().Custom).To(Equal(&contract.CustomProfiles{Live: []string{}}))
		Expect(r.svc.SetSandboxProfile(ctx, alice, id, "golang")).To(MatchError(studio.ErrSandboxProfileUnknown))
	})

	It("runs base and says nothing of custom profiles when the list cannot be read", func() {
		r := rig(true, nil)
		id := create(r.svc, alice)
		pick(r, id, "golang")
		down := errors.New("owner down")
		owner.set(down)
		prompt := turnPrompt(r.svc, r.h, id)
		Expect(prompt).To(ContainSubstring("The sandbox profile is base."))
		Expect(withoutWorkDir(r.fa.lastOpts())).To(Equal(contract.ExecutionCall{Profile: "base"}))
		Expect(r.svc.SetSandboxProfile(ctx, alice, id, "golang")).To(MatchError(down))
		calls, withEx = nil, nil
		pick(r, id, "heavy")
		Expect(withEx).To(Equal([]bool{false}))
	})

	It("offers none and sends nothing to an add-on that does not declare them", func() {
		r := rig(false, nil)
		id := create(r.svc, alice)
		_, list, _, err := r.svc.SandboxProfileChoices(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(list)).To(Equal([]string{"base", "media", "heavy"}))
		Expect(r.svc.SetSandboxProfile(ctx, alice, id, "golang")).To(MatchError(studio.ErrSandboxProfileUnknown))
		pick(r, id, "heavy")
		r.run(alice, id)
		Expect(r.fa.lastOpts().Custom).To(BeNil())
		Expect(withEx).To(Equal([]bool{false}))
	})

	It("hands the definition to the preparation, pinned or not", func() {
		r := rig(true, nil)
		r.setPolicy(sandboxpolicy.Policy{PinPrevious: []string{"golang"}})
		id := create(r.svc, alice)
		pick(r, id, "golang")
		Expect(r.fa.prepared).To(Equal([][4]string{{alice, id, "sandbox", "golang"}}))
		Expect(calls).To(HaveLen(1))
		Expect(calls[0].Custom.Selected.Image).To(Equal(goImage))
		Expect(calls[0].Custom.Live).To(Equal([]string{"golang"}))
	})

	It("is idle until the add-on reports the state of this image", func() {
		r := rig(true, nil)
		state := func() studio.ProfileImageState {
			GinkgoHelper()
			_, list, _, err := r.svc.AdminSandboxProfiles(ctx, "root")
			Expect(err).NotTo(HaveOccurred())
			Expect(list).To(HaveLen(4))
			return list[3].State
		}
		status := func(s string) { r.fa.mu.Lock(); defer r.fa.mu.Unlock(); r.fa.status = s }
		Expect(state()).To(Equal(studio.ProfileImageState{Phase: "idle"}))
		status(`{"profiles":[{"id":"golang","phase":"ready","rev":"0000000000000000"}]}`)
		Expect(state()).To(Equal(studio.ProfileImageState{Phase: "idle"}))
		status(`{"profiles":[{"id":"golang","phase":"ready","rev":"` + contract.ImageRev(goImage) + `"}]}`)
		Expect(state()).To(Equal(studio.ProfileImageState{Phase: "ready"}))
	})

	It("never shows an image reference in an error or a tool result, even to an administrator", func() {
		r := rig(true, func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Tool: "sandbox_profile", Args: `{"action":"use","profile":"golang"}`},
				{Tool: "sandbox_profile", Args: `{"action":"list"}`}, {Say: "ok"}}
		})
		other := "https://registry.example/v2/team/go/blobs/sha256:" + strings.Repeat("b", 64)
		r.fa.status = `{"profiles":[{"id":"golang","phase":"failed","rev":"` + contract.ImageRev(goImage) + `","error":"pull ` + goImage + ` (registry.example/team/go): GET ` + other + `: denied"}]}`
		id := create(r.svc, "root")
		r.run("root", id)
		results := r.h.ResultsFor("sandbox_profile")
		Expect(results).To(HaveLen(2))
		for _, res := range results {
			Expect(res.Out).NotTo(ContainSubstring("sha256:"))
			Expect(res.Out).NotTo(ContainSubstring("registry.example"))
		}
		v, err := r.svc.SandboxProfiles(ctx, "root", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.FallbackReason).To(Equal("pull the image (the image): GET the image denied"))
	})
	for name, backend := range map[string]struct{ mode, status string }{
		"the host backend":                        {"host", `{"ok":true}`},
		"the host backend, known from its status": {"", `{"ok":true,"setting":"host","active":"host"}`},
		"a backend that is off":                   {"", `{"ok":true,"setting":"off","active":""}`},
	} {
		It("offers no custom profile on "+name+", and still names the live ones", func() {
			r := rig(true, nil)
			r.fa.mode, r.fa.status = backend.mode, backend.status
			r.setPolicy(sandboxpolicy.Policy{Default: "golang"})
			_, list, def, err := r.svc.SandboxProfileChoices(ctx, alice)
			Expect(err).NotTo(HaveOccurred())
			Expect(ids(list)).To(Equal([]string{"base", "media", "heavy"}))
			Expect(def).To(Equal("base"))
			_, list, _, err = r.svc.AdminSandboxProfiles(ctx, "root")
			Expect(err).NotTo(HaveOccurred())
			Expect(ids(list)).To(Equal([]string{"base", "media", "heavy"}))
			id := create(r.svc, alice)
			Expect(r.svc.SetSandboxProfile(ctx, alice, id, "golang")).To(MatchError(studio.ErrSandboxProfileUnknown))
			prompt := turnPrompt(r.svc, r.h, id)
			Expect(prompt).NotTo(ContainSubstring("golang"))
			Expect(r.h.LastToolDescription("bash")).NotTo(ContainSubstring("golang"))
			Expect(r.fa.lastOpts().Profile).To(Equal("base"))
			Expect(r.fa.lastOpts().Custom).To(Equal(&contract.CustomProfiles{Live: []string{"golang"}}))
		})
	}

	It("still offers custom profiles when the isolation is not known", func() {
		r := rig(true, nil)
		r.fa.mode = ""
		_, list, _, err := r.svc.SandboxProfileChoices(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(list)).To(ContainElement("golang"))
	})

	It("does not read the status again for each command of a turn when the isolation is not known", func() {
		probesFor := func(commands int) int {
			GinkgoHelper()
			r := rig(true, func(workspace.Actor, string) []studiotest.ToolStep {
				steps := []studiotest.ToolStep{}
				for range commands {
					steps = append(steps, studiotest.ToolStep{Tool: "bash", Args: `{"command":"true"}`})
				}
				return append(steps, studiotest.ToolStep{Say: "ok"})
			})
			r.fa.mode = ""
			id := create(r.svc, alice)
			r.run(alice, id)
			r.fa.mu.Lock()
			defer r.fa.mu.Unlock()
			Expect(r.fa.opts).To(HaveLen(commands))
			return r.fa.probes
		}
		one := probesFor(1)
		Expect(one).To(BeNumerically("<=", 2))
		Expect(probesFor(5)).To(Equal(one))
	})

	It("shows base, with the reason, while the list cannot be read", func() {
		r := rig(true, func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Tool: "sandbox_profile", Args: `{"action":"list"}`},
				{Tool: "sandbox_profile", Args: `{"action":"use","profile":"media"}`},
				{Tool: "load_skill", Args: `{"name":"cut"}`}, {Say: "ok"}}
		})
		Expect(r.f.EnsureShared(ctx)).To(Succeed())
		_, err := r.f.Store().Put(ctx, workspace.Actor{Principal: files.AdminPrincipal}, "/skills/cut/SKILL.md",
			strings.NewReader("---\nname: cut\ndescription: Cut video.\nsandbox: media\n---\nRun ffmpeg.\n"), workspace.PutOptions{Overwrite: true})
		Expect(err).NotTo(HaveOccurred())
		id := create(r.svc, alice)
		pick(r, id, "media")
		owner.set(errors.New("owner down"))
		v, err := r.svc.SandboxProfiles(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Profile).To(Equal("base"))
		Expect(v.Selected).To(Equal("media"))
		Expect(v.Source).To(Equal(studio.ProfileFromDefault))
		Expect(v.Fallback).To(BeTrue())
		Expect(v.FallbackReason).To(Equal("the custom profiles cannot be read now"))
		r.run(alice, id)
		res := r.h.ResultsFor("sandbox_profile")
		Expect(res).To(HaveLen(2))
		Expect(res[0].Out).To(ContainSubstring("This chat runs the base profile."))
		Expect(res[0].Out).To(ContainSubstring("the custom profiles cannot be read now"))
		Expect(res[1].Out).To(ContainSubstring("The sandbox profile is base now."))
		Expect(res[1].Out).To(ContainSubstring("the custom profiles cannot be read now"))
		Expect(res[1].Out).NotTo(ContainSubstring("image is not available"))
		skill := r.h.ResultsFor("load_skill")
		Expect(skill).To(HaveLen(1))
		Expect(skill[0].Out).To(ContainSubstring("this chat runs base."))
	})

	Describe("preparing from the settings", func() {
		It("sends the definition with a constant scope", func() {
			r := rig(true, nil)
			Expect(r.svc.PrepareSandboxProfile(ctx, "root", "golang")).To(Succeed())
			Expect(r.fa.prepared).To(Equal([][4]string{{"root", "sandbox-settings", "sandbox", "golang"}}))
			Expect(calls).To(HaveLen(1))
			Expect(calls[0].Custom.Selected.Image).To(Equal(goImage))
			Expect(calls[0].Custom.Live).To(Equal([]string{"golang"}))
		})

		It("refuses a shipped and an unknown profile", func() {
			r := rig(true, nil)
			for _, id := range []string{"heavy", "nope", ""} {
				Expect(r.svc.PrepareSandboxProfile(ctx, "root", id)).To(MatchError(studio.ErrSandboxProfileUnknown), id)
			}
			Expect(r.fa.prepared).To(BeEmpty())
		})

		It("refuses an add-on that does not declare custom profiles", func() {
			r := rig(false, nil)
			Expect(r.svc.PrepareSandboxProfile(ctx, "root", "golang")).To(MatchError(studio.ErrNoSandboxProfiles))
			Expect(r.fa.prepared).To(BeEmpty())
		})

		It("refuses a backend that runs no custom image", func() {
			r := rig(true, nil)
			r.fa.mode = "host"
			Expect(r.svc.PrepareSandboxProfile(ctx, "root", "golang")).To(MatchError(studio.ErrNoSandboxProfiles))
			Expect(r.fa.prepared).To(BeEmpty())
		})

		It("returns the read error of the list", func() {
			r := rig(true, nil)
			down := errors.New("owner down")
			owner.set(down)
			Expect(r.svc.PrepareSandboxProfile(ctx, "root", "golang")).To(MatchError(down))
			Expect(r.fa.prepared).To(BeEmpty())
		})
	})

	It("marks the custom profile in the administrator's view", func() {
		r := rig(true, nil)
		_, list, supported, err := r.svc.AdminSandboxProfiles(ctx, "root")
		Expect(err).NotTo(HaveOccurred())
		Expect(supported).To(BeTrue())
		Expect(list[3].Custom).To(BeTrue())
		Expect(list[2].Custom).To(BeFalse())
		_, _, supported, err = rig(false, nil).svc.AdminSandboxProfiles(ctx, "root")
		Expect(err).NotTo(HaveOccurred())
		Expect(supported).To(BeFalse())
	})

	It("keeps the error of a custom image from a user who is no administrator", func() {
		r := rig(true, nil)
		r.fa.status = `{"profiles":[{"id":"heavy","phase":"failed","error":"registry unreachable"},{"id":"golang","phase":"failed","rev":"` + contract.ImageRev(goImage) + `","error":"registry.internal:5000 refused the login"}]}`
		const generic = "its image could not be prepared"
		view := func(user string) studio.SandboxProfileView {
			GinkgoHelper()
			id := create(r.svc, user)
			Expect(r.svc.SetSandboxProfile(ctx, user, id, "golang")).To(Succeed())
			v, err := r.svc.SandboxProfiles(ctx, user, id)
			Expect(err).NotTo(HaveOccurred())
			Expect(v.Profile).To(Equal("golang"))
			return v
		}
		v := view(alice)
		Expect(v.FallbackReason).To(Equal(generic))
		Expect(v.Profiles[3].State.Error).To(Equal(generic))
		// A shipped image is public, so its error stays.
		Expect(v.Profiles[2].State.Error).To(Equal("registry unreachable"))
		v = view("root")
		Expect(v.FallbackReason).To(Equal("registry.internal:5000 refused the login"))
		Expect(v.Profiles[3].State.Error).To(Equal("registry.internal:5000 refused the login"))
		_, list, _, err := r.svc.AdminSandboxProfiles(ctx, "root")
		Expect(err).NotTo(HaveOccurred())
		Expect(list[3].State.Error).To(Equal("registry.internal:5000 refused the login"))
	})

	It("tells the model a fixed text when a custom image failed, even for an administrator", func() {
		r := rig(true, func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Tool: "sandbox_profile", Args: `{"action":"use","profile":"golang"}`},
				{Tool: "sandbox_profile", Args: `{"action":"list"}`}, {Say: "ok"}}
		})
		r.fa.status = `{"profiles":[{"id":"golang","phase":"failed","rev":"` + contract.ImageRev(goImage) + `","error":"registry.internal:5000 refused the login"}]}`
		id := create(r.svc, "root")
		r.run("root", id)
		results := r.h.ResultsFor("sandbox_profile")
		Expect(results).To(HaveLen(2))
		for _, res := range results {
			Expect(res.Out).NotTo(ContainSubstring("registry.internal"))
		}
		Expect(results[0].Out).To(ContainSubstring("(its image could not be prepared)"))
		// The picker of the administrator keeps the real error.
		v, err := r.svc.SandboxProfiles(ctx, "root", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.FallbackReason).To(Equal("registry.internal:5000 refused the login"))
	})

	It("does not blame the release when a custom profile cannot run here", func() {
		r := rig(true, nil)
		r.fa.status = `{"profiles":[{"id":"golang","phase":"absent","rev":"` + contract.ImageRev(goImage) + `"}]}`
		id := create(r.svc, "root")
		Expect(r.svc.SetSandboxProfile(ctx, "root", id, "golang")).To(Succeed())
		v, err := r.svc.SandboxProfiles(ctx, "root", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Fallback).To(BeTrue())
		Expect(v.FallbackReason).To(Equal("the Sandbox cannot run custom images on this host"))
	})

	It("bounds the status read of the administrator's view", func() {
		r := rig(true, nil)
		_, _, _, err := r.svc.AdminSandboxProfiles(context.Background(), "root")
		Expect(err).NotTo(HaveOccurred())
		r.fa.mu.Lock()
		defer r.fa.mu.Unlock()
		Expect(r.fa.probes).To(Equal(1))
		Expect(r.fa.bounded).To(BeTrue())
	})
})
