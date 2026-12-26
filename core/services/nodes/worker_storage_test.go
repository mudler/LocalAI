// SPDX-License-Identifier: MIT
package nodes_test

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakeReclaimWorker struct {
	status []workerctl.ReclaimStatusRequest
	run    []workerctl.ReclaimRunRequest
	reply  workerctl.ReclaimRunReply
	err    error
}

func (f *fakeReclaimWorker) ReclaimStatus(_ context.Context, _ string, req workerctl.ReclaimStatusRequest, _ time.Duration) (*workerctl.ReclaimStatusReply, error) {
	f.status = append(f.status, req)
	if f.err != nil {
		return nil, f.err
	}
	return &workerctl.ReclaimStatusReply{OverrideRevision: req.Override.Revision,
		Categories: []workerctl.ReclaimCategoryState{{Category: "models", Available: true}}}, nil
}

func (f *fakeReclaimWorker) ReclaimRun(_ context.Context, _ string, req workerctl.ReclaimRunRequest, _ time.Duration) (*workerctl.ReclaimRunReply, error) {
	f.run = append(f.run, req)
	if f.err != nil {
		return nil, f.err
	}
	return &f.reply, nil
}

func patch(l workerctl.ReclaimLimits) *workerctl.ReclaimLimitsPatch {
	return &workerctl.ReclaimLimitsPatch{ReclaimLimits: l}
}

var _ = Describe("The storage of a worker, shared by every frontend", func() {
	var (
		db       *gorm.DB
		registry *nodes.NodeRegistry
		other    *nodes.NodeRegistry // a second frontend on the same database
		worker   *fakeReclaimWorker
		ctx      context.Context
	)
	off, size := false, "5GB"

	BeforeEach(func() {
		var err error
		ctx = context.Background()
		db = testutil.SetupTestDB()
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		other, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		worker = &fakeReclaimWorker{}
	})

	register := func(name string, protocol int) *nodes.BackendNode {
		GinkgoHelper()
		n := &nodes.BackendNode{Name: name, NodeType: nodes.NodeTypeBackend, Address: "10.0.0.1:50051", ReclaimProtocol: protocol}
		Expect(registry.Register(ctx, n, true)).To(Succeed())
		return n
	}
	service := func(r *nodes.NodeRegistry) *nodes.WorkerStorage {
		return &nodes.WorkerStorage{Registry: r, Control: worker}
	}

	It("counts a backend node of an older version, and no other", func() {
		a := register("a", 1)
		register("b", 1)
		agent := &nodes.BackendNode{Name: "agent", NodeType: "agent", Address: "10.0.0.2:1"}
		Expect(registry.Register(ctx, agent, true)).To(Succeed())
		Expect(other.HasOlderWorkers(ctx, a.ID)).To(BeFalse())
		old := register("old", 0)
		Expect(other.HasOlderWorkers(ctx, a.ID)).To(BeTrue())
		Expect(other.HasOlderWorkers(ctx, old.ID)).To(BeFalse())
		Expect(db.Model(&nodes.BackendNode{}).Where("id = ?", old.ID).
			Updates(map[string]any{"status": nodes.StatusOffline, "last_heartbeat": time.Now().Add(-48 * time.Hour)}).Error).To(Succeed())
		Expect(other.HasOlderWorkers(ctx, a.ID)).To(BeFalse())
	})

	It("takes back the claim of a worker that returns to an older version", func() {
		a := register("a", 1)
		b := register("b", 1)
		register("b", 0)
		Expect(registry.HasOlderWorkers(ctx, a.ID)).To(BeTrue())
		Expect(registry.SetReclaimProtocol(ctx, b.ID, 1)).To(Succeed())
		Expect(registry.HasOlderWorkers(ctx, a.ID)).To(BeFalse())
	})

	It("expires the claim that nothing refreshes while the node keeps beating", func() {
		a := register("a", 1)
		b := register("b", 1)
		// A frontend of an older version takes the beats of a worker that was
		// downgraded: they move last_heartbeat and leave the claim alone.
		beatLater := func(d time.Duration) {
			GinkgoHelper()
			Expect(db.Model(&nodes.BackendNode{}).Where("id = ?", b.ID).
				Update("last_heartbeat", time.Now().Add(d)).Error).To(Succeed())
		}
		beatLater(time.Minute)
		Expect(other.HasOlderWorkers(ctx, a.ID)).To(BeFalse())
		beatLater(5 * time.Minute)
		Expect(other.HasOlderWorkers(ctx, a.ID)).To(BeTrue())
		view, err := service(other).Status(ctx, b.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(view.Reason).To(Equal("older_worker"))

		// A node that is silent keeps what it last claimed.
		beatLater(-time.Hour)
		Expect(other.HasOlderWorkers(ctx, a.ID)).To(BeFalse())
	})

	It("keeps the files staged through any frontend, until the node is removed", func() {
		a := register("a", 1)
		Expect(registry.RecordStagedFiles(ctx, a.ID, "m", []string{"x", "y"})).To(Succeed())
		Expect(other.RecordStagedFiles(ctx, a.ID, "m", []string{"y", "z"})).To(Succeed())
		Expect(other.StagedFiles(ctx, a.ID)).To(Equal(map[string][]string{"m": {"x", "y", "z"}}))
		Expect(registry.Deregister(ctx, a.ID)).To(Succeed())
		Expect(other.StagedFiles(ctx, a.ID)).To(BeEmpty())
	})

	It("sets the low mark of the disk prompt cache of one worker, older workers included", func() {
		a := register("a", 0)
		changed := 0
		usage := &fakeCacheUsage{}
		svc := service(registry)
		svc.PromptCache = usage
		svc.ClusterPromptCache = func() nodes.ClusterPromptCache { return nodes.ClusterPromptCache{LowFreeMiB: 4096, ReclaimOn: true} }
		svc.OnPromptCacheChange = func() { changed++ }

		mib := 1024
		view, err := svc.SetSettings(ctx, a.ID, nil, nil, &workerctl.PromptCacheOverridePatch{LowFreeMiB: &mib})
		Expect(err).ToNot(HaveOccurred())
		Expect(changed).To(Equal(1))
		Expect(view.Supported).To(BeFalse(), "the storage reclaim needs a newer worker")
		Expect(view.PromptCache.Reported).To(BeTrue())
		Expect(view.PromptCache.Status.State).To(Equal(pc.StatePaused))
		Expect(view.PromptCache.LowFreeOverrideMiB).To(Equal(1024))
		Expect(view.PromptCache.ClusterLowFreeMiB).To(Equal(4096))
		node, err := other.Get(ctx, a.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(nodes.ReclaimOverrideOf(node).PromptCacheLowFreeMiB()).To(Equal(1024))

		var patch workerctl.PromptCacheOverridePatch
		Expect(json.Unmarshal([]byte(`{"low_free_mib":null}`), &patch)).To(Succeed())
		view, err = svc.SetSettings(ctx, a.ID, nil, nil, &patch)
		Expect(err).ToNot(HaveOccurred())
		Expect(view.PromptCache.LowFreeOverrideMiB).To(BeZero())

		_, err = svc.SetSettings(ctx, a.ID, nil, nil, &workerctl.PromptCacheOverridePatch{LowFreeMiB: &mib})
		Expect(err).ToNot(HaveOccurred())
		view, err = svc.ClearSettings(ctx, a.ID, nodes.PromptCacheCategory)
		Expect(err).ToNot(HaveOccurred())
		Expect(view.PromptCache.LowFreeOverrideMiB).To(BeZero())
		Expect(changed).To(Equal(4))

		zero := 0
		_, err = svc.SetSettings(ctx, a.ID, nil, nil, &workerctl.PromptCacheOverridePatch{LowFreeMiB: &zero})
		Expect(err).To(MatchError(nodes.ErrInvalidStorageRequest))
		Expect(json.Unmarshal([]byte(`{"low_mib":1}`), &patch)).ToNot(Succeed())

		usage.err = errors.New("no answer")
		view, err = svc.Status(ctx, a.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(view.PromptCache.Reported).To(BeFalse())
		Expect(view.PromptCache.Error).To(Equal("no answer"))
	})

	It("keeps an override for every frontend and over a re-registration", func() {
		a := register("a", 1)
		view, err := service(registry).SetSettings(ctx, a.ID, patch(workerctl.ReclaimLimits{Enabled: &off}), nil, nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(view.Override.Revision).To(Equal(int64(1)))
		Expect(view.OverrideApplied).To(BeTrue())
		_, err = service(other).SetSettings(ctx, a.ID, nil, patch(workerctl.ReclaimLimits{MaxSize: &size}), nil)
		Expect(err).ToNot(HaveOccurred())
		register("a", 1)

		node, err := other.Get(ctx, a.ID)
		Expect(err).ToNot(HaveOccurred())
		o := nodes.ReclaimOverrideOf(node)
		Expect(o.Revision).To(Equal(int64(2)))
		Expect(o.Models).To(Equal(&workerctl.ReclaimLimits{Enabled: &off}))
		Expect(o.Staging).To(Equal(&workerctl.ReclaimLimits{MaxSize: &size}))

		view, err = service(registry).ClearSettings(ctx, a.ID, "models")
		Expect(err).ToNot(HaveOccurred())
		Expect(view.Override).To(Equal(workerctl.ReclaimOverride{Revision: 3, Staging: &workerctl.ReclaimLimits{MaxSize: &size}}))
		view, err = service(other).ClearSettings(ctx, a.ID, "")
		Expect(err).ToNot(HaveOccurred())
		Expect(view.Override).To(Equal(workerctl.ReclaimOverride{Revision: 4}))
		Expect(worker.status[len(worker.status)-1].Override.Revision).To(Equal(int64(4)))
	})

	It("refuses a bad value and an unknown node", func() {
		a := register("a", 1)
		bad := "soon"
		_, err := service(registry).SetSettings(ctx, a.ID, patch(workerctl.ReclaimLimits{TTL: &bad}), nil, nil)
		Expect(err).To(MatchError(nodes.ErrInvalidStorageRequest))
		_, err = service(registry).SetSettings(ctx, a.ID, nil, nil, nil)
		Expect(err).To(MatchError(nodes.ErrInvalidStorageRequest))
		_, err = service(registry).ClearSettings(ctx, a.ID, "outputs")
		Expect(err).To(MatchError(nodes.ErrInvalidStorageRequest))
		_, err = service(registry).Status(ctx, "nope")
		Expect(err).To(MatchError(nodes.ErrNodeNotFound))
	})

	It("shows an older worker as unsupported without calling it", func() {
		a := register("a", 0)
		view, err := service(registry).Status(ctx, a.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(view.Supported).To(BeFalse())
		Expect(view.Reason).To(Equal("older_worker"))
		run, err := service(registry).Run(ctx, a.ID, "models", false)
		Expect(err).ToNot(HaveOccurred())
		Expect(run.Supported).To(BeFalse())
		Expect(worker.status).To(BeEmpty())
		Expect(worker.run).To(BeEmpty())
	})

	It("shows a worker that does not answer as unreachable", func() {
		a := register("a", 1)
		worker.err = errors.New("no route")
		view, err := service(registry).Status(ctx, a.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(view.Supported).To(BeTrue())
		Expect(view.Reachable).To(BeFalse())
		Expect(view.Reason).To(Equal("unreachable"))
	})

	It("runs on the worker and maps its refusals", func() {
		a := register("a", 1)
		worker.reply = workerctl.ReclaimRunReply{Plan: &reclaim.PlanView{Category: "models", DryRun: true}}
		run, err := service(registry).Run(ctx, a.ID, "models", true)
		Expect(err).ToNot(HaveOccurred())
		Expect(run.Plan.Category).To(Equal("models"))
		Expect(worker.run[0].DryRun).To(BeTrue())

		worker.reply = workerctl.ReclaimRunReply{Reason: workerctl.ReasonDisabled}
		_, err = service(registry).Run(ctx, a.ID, "models", false)
		Expect(err).To(MatchError(reclaim.ErrCategoryDisabled))

		worker.reply = workerctl.ReclaimRunReply{Limit: &workerctl.ReclaimLimitError{Category: "models", LimitKind: "max_size", Limit: 1}}
		_, err = service(registry).Run(ctx, a.ID, "models", false)
		var limit *reclaim.StorageLimitError
		Expect(errors.As(err, &limit)).To(BeTrue())

		// A dry run of a blocked worker is a view, not an error.
		worker.reply = workerctl.ReclaimRunReply{Reason: workerctl.BlockedShared, Plan: &reclaim.PlanView{DryRun: true}}
		run, err = service(registry).Run(ctx, a.ID, "models", true)
		Expect(err).ToNot(HaveOccurred())
		Expect(run.Reason).To(Equal(workerctl.BlockedShared))
		_, err = service(registry).Run(ctx, a.ID, "models", false)
		var blocked *nodes.StorageBlockedError
		Expect(errors.As(err, &blocked)).To(BeTrue())

		_, err = service(registry).Run(ctx, a.ID, "outputs", true)
		Expect(err).To(MatchError(nodes.ErrInvalidStorageRequest))
	})
})

// fakeCacheUsage is a worker that reports a paused disk prompt cache.
type fakeCacheUsage struct {
	nodes.PromptCacheControl
	err error
}

func (f *fakeCacheUsage) PromptCacheUsage(context.Context, string, time.Duration) (*workerctl.PromptCacheUsageReply, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &workerctl.PromptCacheUsageReply{Enabled: true, Usage: json.RawMessage(`{"status":{"state":"paused_low_disk"}}`)}, nil
}
