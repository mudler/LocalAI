package studio

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/proposals"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/scripted"
)

var _ = Describe("script_addon proposals", func() {
	ctx := context.Background()
	hello := func() string {
		b, err := json.Marshal(map[string]any{"files": map[string]string{
			"addon.json":     `{"id":"hello-js","version":"0.1.0","title":"Hello","description":"Greets."}`,
			"script/main.js": "addon.tool({name: 'greet'})",
		}})
		Expect(err).NotTo(HaveOccurred())
		return string(b)
	}
	newKind := func(sa ScriptAddons) (proposals.Kind, *Service) {
		s := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil)), d: Deps{ScriptAddons: sa}}
		return (&Changes{s: s}).scriptAddonKind(), s
	}

	It("is a sensitive kind that no model proposes through propose_change", func() {
		k, _ := newKind(nil)
		Expect(k.Name).To(Equal(contract.ChangeScriptAddon))
		Expect(k.Sensitive).To(BeTrue())
		Expect(k.Internal).To(BeTrue())
		Expect(k.Dest).NotTo(BeNil())
	})

	It("keeps the source in a folder of the home named by the id", func() {
		k, _ := newKind(nil)
		p, err := k.Path(proposals.Aim{Scope: contract.ScopeUser, Target: "hello-js"})
		Expect(err).NotTo(HaveOccurred())
		Expect(p).To(Equal("scripts/hello-js"))
		for _, aim := range []proposals.Aim{
			{Scope: contract.ScopeAgent, Target: "hello-js"},
			{Scope: contract.ScopeUser, Target: "Hello"},
			{Scope: contract.ScopeUser, Target: "../x"},
			{Scope: contract.ScopeUser, Target: contract.ReservedAddonIDs()[0]},
		} {
			_, err := k.Path(aim)
			Expect(err).To(MatchError(proposals.ErrBadTarget), "%+v", aim)
		}
	})

	It("checks the files and that the id matches the target", func() {
		k, _ := newKind(nil)
		in := proposals.CheckInput{Aim: proposals.Aim{Scope: contract.ScopeUser, Target: "hello-js"}, Content: hello()}
		Expect(k.Check(in)).To(Succeed())
		in.Aim.Target = "other-js"
		Expect(k.Check(in)).To(MatchError(ContainSubstring("the target is")))
		in.Aim.Target, in.Content = "hello-js", `{"files":{"addon.json":"{}","index.html":"x"}}`
		Expect(k.Check(in)).To(MatchError(ContainSubstring("not a file of a script add-on")))
	})

	It("refuses when the server does not run script add-ons", func() {
		k, s := newKind(nil)
		Expect(k.Dest.Prepare(ctx, proposals.ApplyInput{})).To(MatchError(ContainSubstring("not turned on")))
		off := &fakeScriptAddons{}
		k, s = newKind(off)
		Expect(k.Dest.Prepare(ctx, proposals.ApplyInput{})).To(MatchError(ContainSubstring("not turned on")))
		err := s.applyScriptAddon(ctx, proposals.ApplyInput{Owner: "alice", Proposal: contract.ChangeProposal{Content: hello()}})
		Expect(err).To(MatchError(ContainSubstring("not turned on")))
		Expect(off.staged).To(BeEmpty())
		off.on = true
		Expect(k.Dest.Prepare(ctx, proposals.ApplyInput{})).To(Succeed())
	})

	It("stages nothing when the build cannot run", func() {
		sa := &fakeScriptAddons{on: true}
		_, s := newKind(sa)
		// The service has no home folder here, so the build stops before it stages.
		err := s.applyScriptAddon(ctx, proposals.ApplyInput{Owner: "alice", Proposal: contract.ChangeProposal{Content: hello()}})
		Expect(err).To(HaveOccurred())
		Expect(sa.staged).To(BeEmpty())
	})

	It("words the findings for the card", func() {
		text := scriptFindingsText([]scripted.Finding{
			{Severity: scripted.SeverityError, Code: "tool_kind", Message: "read tools only"},
			{Severity: scripted.SeverityWarning, Code: "w", Message: "ignored"},
		})
		Expect(text).To(Equal("the script add-on was not built: read tools only"))
	})
})

type fakeScriptAddons struct {
	on     bool
	staged []string
}

func (f *fakeScriptAddons) Enabled() bool       { return f.on }
func (f *fakeScriptAddons) Host() scripted.Host { return scripted.Host{} }
func (f *fakeScriptAddons) Platform() (string, string, []byte, error) {
	return "linux", "amd64", []byte("bin"), nil
}
func (f *fakeScriptAddons) Stage(_ context.Context, _ string, z scripted.Assembled) (ScriptStaged, error) {
	f.staged = append(f.staged, z.FileName)
	return ScriptStaged{ID: "f1", SHA256: "abc"}, nil
}
