package workspace_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

var _ = Describe("ViewKey", func() {
	base := func() workspace.View {
		return workspace.View{
			Actor: workspace.Actor{Principal: "user:a", Groups: []string{"g1", "g2"}, ChatID: "1"},
			Mounts: []workspace.Mount{
				{Path: "/users/a", At: "home", NodeID: 7, Mode: workspace.ModeWrite},
				{Path: "/shared/x", At: "shared-x", NodeID: 9, Mode: workspace.ModeRead},
			},
		}
	}
	key := workspace.ViewKey(base())

	It("is the same for another chat, another order of mounts and of groups", func() {
		v := base()
		v.Actor.ChatID = "2"
		v.Actor.Groups = []string{"g2", "g1"}
		v.Mounts[0], v.Mounts[1] = v.Mounts[1], v.Mounts[0]
		v.Notes = []string{"a sentence for the prompt"}
		Expect(workspace.ViewKey(v)).To(Equal(key))
	})

	DescribeTable("differs when who reads or what is read differs",
		func(change func(*workspace.View)) {
			v := base()
			change(&v)
			Expect(workspace.ViewKey(v)).ToNot(Equal(key))
		},
		Entry("principal", func(v *workspace.View) { v.Actor.Principal = "user:b" }),
		Entry("groups", func(v *workspace.View) { v.Actor.Groups = []string{"g1"} }),
		Entry("fence", func(v *workspace.View) {
			v.Actor = v.Actor.Fenced(workspace.FenceRoot{Node: 7, Mode: workspace.ModeWrite})
		}),
		Entry("folder", func(v *workspace.View) { v.Mounts[0].NodeID = 8 }),
		Entry("path", func(v *workspace.View) { v.Mounts[0].Path = "/users/a/sub" }),
		Entry("place", func(v *workspace.View) { v.Mounts[1].At = "shared-y" }),
		Entry("mode", func(v *workspace.View) { v.Mounts[0].Mode = workspace.ModeRead }),
		Entry("gated children", func(v *workspace.View) { v.Mounts[0].Shown = "skill-a" }),
		Entry("one folder less", func(v *workspace.View) { v.Mounts = v.Mounts[:1] }),
	)

	It("tells a fence of two layers from one layer with both roots", func() {
		r1 := workspace.FenceRoot{Node: 7, Mode: workspace.ModeWrite}
		r2 := workspace.FenceRoot{Node: 9, Mode: workspace.ModeRead}
		one, two := base(), base()
		one.Actor = one.Actor.Fenced(r1, r2)
		two.Actor = two.Actor.Fenced(r1).Fenced(r2)
		Expect(workspace.ViewKey(one)).ToNot(Equal(workspace.ViewKey(two)))
	})
})
