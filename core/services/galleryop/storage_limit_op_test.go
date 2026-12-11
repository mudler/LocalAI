package galleryop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/pkg/system"
)

// An install that storage reclaim refuses fails in the background, so the job
// status is the only place a client can read which limit stopped it.
var _ = Describe("storage limit of a failed operation", func() {
	run := func(opaque bool) *galleryop.OpStatus {
		dir, err := os.MkdirTemp("", "storage-limit-*")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(os.RemoveAll(dir)).To(Succeed()) })
		systemState, err := system.GetSystemState(system.WithBackendPath(dir))
		Expect(err).NotTo(HaveOccurred())

		svc := galleryop.NewGalleryService(&config.ApplicationConfig{SystemState: systemState, OpaqueErrors: opaque}, nil)
		svc.SetBackendManager(scriptedUpgradeManager{err: fmt.Errorf("not enough storage: %w", &reclaim.StorageLimitError{
			Category: reclaim.CategoryModels, Needed: 50, LimitKind: "max_size", Limit: 40, Shortfall: 10,
		})})
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		Expect(svc.Start(ctx, nil, systemState)).To(Succeed())
		svc.EnqueueBackendOp(galleryop.ManagementOp[gallery.GalleryBackend, any]{ID: "op", GalleryElementName: "b"})
		Eventually(func() bool {
			st := svc.GetStatus("op")
			return st != nil && st.Processed
		}, "5s", "20ms").Should(BeTrue())
		return svc.GetStatus("op")
	}

	It("carries the category, the size needed and the limit", func() {
		Expect(run(false).StorageLimit).To(Equal(&reclaim.LimitFailure{
			Category: "models", Needed: 50, LimitKind: "max_size", Limit: 40, ShortfallBytes: 10,
		}))
	})

	It("says no more than the opaque error when errors are opaque", func() {
		st := run(true)
		Expect(st.Error).To(MatchError("an error occurred"))
		Expect(st.StorageLimit).To(BeNil())
	})

	It("keeps the facts across the wire", func() {
		data, err := json.Marshal(galleryop.OpStatus{Processed: true, StorageLimit: &reclaim.LimitFailure{Category: "models", Needed: 50}})
		Expect(err).NotTo(HaveOccurred())
		var back galleryop.OpStatus
		Expect(json.Unmarshal(data, &back)).To(Succeed())
		Expect(back.StorageLimit).To(Equal(&reclaim.LimitFailure{Category: "models", Needed: 50}))
	})
})
