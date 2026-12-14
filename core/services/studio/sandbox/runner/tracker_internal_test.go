//go:build linux || darwin

package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/sandbox/sbtest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the check for files changed elsewhere", Ordered, func() {
	var (
		ctx  = context.Background()
		st   workspace.Store
		view workspace.View
		trk  *tracker
	)
	put := func(p, body string) {
		GinkgoHelper()
		_, err := st.Put(ctx, sbtest.Admin, p, strings.NewReader(body), workspace.PutOptions{Overwrite: true})
		Expect(err).NotTo(HaveOccurred())
	}
	// own makes n writes that the sandbox's tracker counts as its own.
	own := func(n int) {
		GinkgoHelper()
		before, err := st.ChangesSince(ctx, sbtest.Admin, 0, 1000)
		Expect(err).NotTo(HaveOccurred())
		var last int64
		if len(before) > 0 {
			last = before[len(before)-1].Rev
		}
		for i := range n {
			put("/w/mine.txt", fmt.Sprint(i))
		}
		for since := last; ; {
			sets, err := st.ChangesSince(ctx, sbtest.Admin, since, 1000)
			Expect(err).NotTo(HaveOccurred())
			for _, cs := range sets {
				trk.own[cs.Rev] = true
				since = cs.Rev
			}
			if len(sets) < 1000 {
				break
			}
		}
	}
	// One journal for the specs, in order: it is slow to write.
	BeforeAll(func() {
		st = sbtest.OpenStore()
		put("/w/other.txt", "x")
		var err error
		view, err = st.View(ctx, sbtest.Admin, []workspace.MountRequest{{Path: "/w", At: "home", Mode: workspace.ModeWrite}})
		Expect(err).NotTo(HaveOccurred())
		trk = &tracker{Store: st}
		_, err = trk.Materialize(ctx, view, filepath.Join(GinkgoT().TempDir(), "lower"))
		Expect(err).NotTo(HaveOccurred())
		own(1100) // more than one window of change sets
	})

	It("does not take the writes of the sandbox itself for a change by somebody else", func() {
		before := trk.base
		stale, err := trk.stale(ctx, sbtest.Admin, view)
		Expect(err).NotTo(HaveOccurred())
		Expect(stale).To(BeFalse())
		Expect(trk.base).To(BeNumerically(">", before), "the window moves on past the sets that are its own")
		Expect(trk.own).To(BeEmpty(), "the revisions it passed are forgotten")
	})

	It("finds a change by somebody else after that many writes of the sandbox itself", func() {
		put("/w/other.txt", "theirs")
		stale, err := trk.stale(ctx, sbtest.Admin, view)
		Expect(err).NotTo(HaveOccurred())
		Expect(stale).To(BeTrue())
	})
})

var _ = Describe("view keys through the runner", func() {
	It("passes them to the store without moving the revision of the sandbox", func() {
		st := sbtest.OpenStore()
		_, err := st.Mkdir(context.Background(), sbtest.Admin, "/proj")
		Expect(err).NotTo(HaveOccurred())
		v, err := st.View(context.Background(), sbtest.Admin, []workspace.MountRequest{{Path: "/proj", At: "proj", Mode: workspace.ModeRead}})
		Expect(err).NotTo(HaveOccurred())
		trk := &tracker{Store: sbtest.Keyed(st)}
		key, err := trk.ViewKey(context.Background(), v)
		Expect(err).NotTo(HaveOccurred())
		Expect(key).To(Equal(workspace.ViewKey(v)))
		_, built, err := trk.MaterializeKeyed(context.Background(), v, filepath.Join(GinkgoT().TempDir(), "tree"))
		Expect(err).NotTo(HaveOccurred())
		Expect(built).To(Equal(key))
		Expect(trk.base).To(BeZero())
	})

	It("fails with a store that has none", func() {
		_, err := (&tracker{Store: sbtest.OpenStore()}).ViewKey(context.Background(), workspace.View{})
		Expect(err).To(HaveOccurred())
	})
})
