// SPDX-License-Identifier: MIT
package worker

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/workerctl"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Storage reclaim of a worker, controlled from the frontend", func() {
	var (
		dir, models, staging string
		cfg                  Config
	)
	on, off := true, false
	str := func(s string) *string { return &s }

	BeforeEach(func() {
		dir = canonicalWorkerTempDir()
		models, staging = filepath.Join(dir, "models"), filepath.Join(dir, "staging")
		Expect(os.MkdirAll(models, 0o755)).To(Succeed())
		Expect(os.MkdirAll(staging, 0o755)).To(Succeed())
		cfg = Config{ModelsPath: models, ReclaimModelsEnabled: true, ReclaimStagingTTL: "2h"}
	})

	start := func(nodeID string) *workerReclaim {
		GinkgoHelper()
		ctl := cfg.newWorkerReclaim(nodeID)
		store, err := cfg.newStagedModels(nodeID, ctl.applying(func(context.Context, workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
			return &workerctl.StagedModelsAnswer{}, nil
		}), func(string) bool { return false })
		Expect(err).ToNot(HaveOccurred())
		ctl.attach(store, []string{staging})
		return ctl
	}

	category := func(r workerctl.ReclaimStatusReply, name reclaim.Category) workerctl.ReclaimCategoryState {
		GinkgoHelper()
		for _, c := range r.Categories {
			if c.Category == string(name) {
				return c
			}
		}
		Fail("no category " + string(name))
		return workerctl.ReclaimCategoryState{}
	}

	oldOutput := func() string {
		GinkgoHelper()
		p := filepath.Join(staging, "localai-output-old.tmp")
		Expect(os.WriteFile(p, []byte("x"), 0o600)).To(Succeed())
		when := time.Now().Add(-3 * time.Hour)
		Expect(os.Chtimes(p, when, when)).To(Succeed())
		return p
	}

	It("reports the settings in force and where each comes from", func() {
		reply := start("n1").status(context.Background(), workerctl.ReclaimStatusRequest{})
		m := category(reply, reclaim.CategoryModels)
		Expect(m.Available).To(BeTrue())
		Expect(m.Settings.Enabled).To(Equal(workerctl.ReclaimBool{Value: true, Source: "default"}))
		Expect(m.Settings.MinFree).To(Equal(workerctl.ReclaimValue{Value: "auto", Source: "default"}))
		s := category(reply, reclaim.CategoryStaging)
		Expect(s.Available).To(BeFalse())
		Expect(s.Reason).To(Equal(workerctl.ReasonDisabled))
		Expect(s.Settings.TTL).To(Equal(workerctl.ReclaimValue{Value: "2h", Source: "flag"}))
	})

	It("lets an override beat the flags and returns to them when it is cleared", func() {
		ctl := start("n1")
		ctl.apply(&workerctl.ReclaimOverride{Revision: 1,
			Models:  &workerctl.ReclaimLimits{Enabled: &off, MaxSize: str("1GB")},
			Staging: &workerctl.ReclaimLimits{Enabled: &on, TTL: str("1h")}})
		reply := ctl.status(context.Background(), workerctl.ReclaimStatusRequest{})
		Expect(reply.OverrideRevision).To(Equal(int64(1)))
		Expect(category(reply, reclaim.CategoryModels).Settings.Enabled).To(Equal(workerctl.ReclaimBool{Value: false, Source: "override"}))
		Expect(category(reply, reclaim.CategoryModels).Settings.MaxSize).To(Equal(workerctl.ReclaimValue{Value: "1GB", Source: "override"}))
		Expect(category(reply, reclaim.CategoryStaging).Settings.TTL).To(Equal(workerctl.ReclaimValue{Value: "1h", Source: "override"}))
		Expect(ctl.sweepTTL()).To(Equal(time.Hour))

		ctl.apply(&workerctl.ReclaimOverride{Revision: 2})
		reply = ctl.status(context.Background(), workerctl.ReclaimStatusRequest{})
		Expect(category(reply, reclaim.CategoryModels).Settings.Enabled.Value).To(BeTrue())
		Expect(category(reply, reclaim.CategoryStaging).Settings.TTL.Source).To(Equal("flag"))
		Expect(ctl.sweepTTL()).To(BeZero())
	})

	It("keeps the override over a restart and ignores an older one", func() {
		start("n1").apply(&workerctl.ReclaimOverride{Revision: 3, Models: &workerctl.ReclaimLimits{Enabled: &off}})
		ctl := start("n1")
		Expect(ctl.settings(reclaim.CategoryModels).Enabled).To(BeFalse())
		ctl.apply(&workerctl.ReclaimOverride{Revision: 2, Models: &workerctl.ReclaimLimits{Enabled: &on}})
		Expect(ctl.settings(reclaim.CategoryModels).Enabled).To(BeFalse())
	})

	It("drops the override of another node identity", func() {
		start("n1").apply(&workerctl.ReclaimOverride{Revision: 3, Models: &workerctl.ReclaimLimits{Enabled: &off}})
		Expect(start("n2").settings(reclaim.CategoryModels).Enabled).To(BeTrue())
	})

	It("deletes nothing while a saved override cannot be read, until the frontend sends it", func() {
		start("n1").apply(&workerctl.ReclaimOverride{Revision: 3})
		files, err := filepath.Glob(filepath.Join(dir, "data", "reclaim-override*.json"))
		Expect(err).ToNot(HaveOccurred())
		Expect(files).To(HaveLen(1))
		Expect(os.WriteFile(files[0], []byte("{"), 0o600)).To(Succeed())
		ctl := start("n1")
		Expect(ctl.settings(reclaim.CategoryModels).Enabled).To(BeFalse())
		ctl.apply(&workerctl.ReclaimOverride{})
		Expect(ctl.settings(reclaim.CategoryModels).Enabled).To(BeTrue())
	})

	It("takes the override that comes with a staged models answer", func() {
		ctl := cfg.newWorkerReclaim("n1")
		query := ctl.applying(func(context.Context, workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
			return &workerctl.StagedModelsAnswer{Override: &workerctl.ReclaimOverride{Revision: 1, Models: &workerctl.ReclaimLimits{Enabled: &off}}}, nil
		})
		_, err := query(context.Background(), workerctl.StagedModelsQuery{})
		Expect(err).ToNot(HaveOccurred())
		Expect(ctl.settings(reclaim.CategoryModels).Enabled).To(BeFalse())
	})

	It("previews a run and carries it out only when asked", func() {
		ctl := start("n1")
		old := oldOutput()
		override := &workerctl.ReclaimOverride{Revision: 1, Staging: &workerctl.ReclaimLimits{Enabled: &on}}
		reply := ctl.run(context.Background(), workerctl.ReclaimRunRequest{Override: override, Category: "staging", DryRun: true})
		Expect(reply.Error).To(BeEmpty())
		Expect(reply.Plan.EvictTotal).To(Equal(1))
		Expect(old).To(BeAnExistingFile())

		reply = ctl.run(context.Background(), workerctl.ReclaimRunRequest{Category: "staging"})
		Expect(reply.Plan.DeletedTotal).To(Equal(1))
		Expect(old).ToNot(BeAnExistingFile())
		Expect(ctl.status(context.Background(), workerctl.ReclaimStatusRequest{}).RecentEvents).To(HaveLen(1))
	})

	It("says why a real run deletes nothing in a disabled category", func() {
		ctl := start("n1")
		old := oldOutput()
		reply := ctl.run(context.Background(), workerctl.ReclaimRunRequest{Category: "staging"})
		Expect(reply.Reason).To(Equal(workerctl.ReasonDisabled))
		Expect(old).To(BeAnExistingFile())
		Expect(ctl.run(context.Background(), workerctl.ReclaimRunRequest{Category: "outputs"}).Error).ToNot(BeEmpty())
	})

	It("reports overlapping staging directories and does not delete there", func() {
		staging = models
		cfg.ReclaimStagingEnabled = true
		ctl := start("n1")
		old := oldOutput()
		s := category(ctl.status(context.Background(), workerctl.ReclaimStatusRequest{}), reclaim.CategoryStaging)
		Expect(s.Available).To(BeFalse())
		Expect(s.Reason).To(Equal(workerctl.ReasonOverlap))
		Expect(ctl.run(context.Background(), workerctl.ReclaimRunRequest{Category: "staging"}).Reason).To(Equal(workerctl.ReasonOverlap))
		Expect(old).To(BeAnExistingFile())
	})

	It("says when the frontend does not answer", func() {
		ctl := cfg.newWorkerReclaim("n1")
		store, err := cfg.newStagedModels("n1", ctl.applying(func(context.Context, workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
			return nil, context.DeadlineExceeded
		}), func(string) bool { return false })
		Expect(err).ToNot(HaveOccurred())
		ctl.attach(store, []string{staging})
		m := category(ctl.status(context.Background(), workerctl.ReclaimStatusRequest{}), reclaim.CategoryModels)
		Expect(m.Available).To(BeFalse())
		Expect(m.Reason).To(Equal(workerctl.ReasonFrontendUnanswered))
	})
})
