package messaging_test

import (
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/messaging"
)

var _ = Describe("Subject rules", func() {
	DescribeTable("accepts served subjects",
		func(subject string) {
			Expect(messaging.ValidateSubject(subject)).To(Succeed())
		},
		Entry("gallery cancel", "gallery.op1.cancel"),
		Entry("single-token wildcard", "gallery.*.cancel"),
		Entry("two wildcards", "nodes.*.files.*"),
		Entry("control subject", "nodes.abc.backend.install"),
		Entry("mcp request", "mcp.tools.execute"),
		Entry("finetune progress", "finetune.job1.progress"),
		Entry("chat events", "chats.events.abc"),
		Entry("chat control", "chats.control.abc"),
		Entry("chat event replay", "chats.replay.abc"),
		Entry("chat jobs", "chats.jobs.abc"),
		Entry("chat start", messaging.SubjectChatStart),
		Entry("add-on host operation", messaging.SubjectAddonHostOp),
		Entry("prompt cache store check", messaging.SubjectPromptCacheStoreCheck),
		Entry("p2p owner change", messaging.SubjectP2POwnerChanged),
	)

	DescribeTable("refuses a root that is not served",
		func(subject string) {
			err := messaging.ValidateSubject(subject)
			Expect(errors.Is(err, messaging.ErrUnservedSubject)).To(BeTrue(), "got %v", err)
			Expect(err.Error()).To(ContainSubstring(subject))
		},
		Entry("unknown root", "bogus.thing"),
		Entry("empty token", "jobs..x"),
		Entry("bare root that is unknown", "telemetry"),
	)

	It("refuses the empty subject", func() {
		Expect(errors.Is(messaging.ValidateSubject(""), messaging.ErrUnservedSubject)).To(BeTrue())
	})

	DescribeTable("refuses wildcards other than a whole single token",
		func(subject string) {
			Expect(errors.Is(messaging.ValidateSubject(subject), messaging.ErrUnsupportedWildcard)).To(BeTrue())
		},
		Entry("full wildcard", "jobs.>"),
		Entry("partial token", "jobs.a*.cancel"),
		Entry("wildcard root", "*.new"),
	)

	DescribeTable("serves every root",
		func(root string) {
			Expect(messaging.ValidateSubject(root + ".x")).To(Succeed())
		},
		Entry("gallery", "gallery"),
		Entry("cache", "cache"), Entry("staging", "staging"), Entry("prefixcache", "prefixcache"),
		Entry("responses", "responses"), Entry("state", "state"), Entry("finetune", "finetune"),
		Entry("chats", "chats"),
		Entry("nodes", "nodes"), Entry("mcp", "mcp"),
	)

	DescribeTable("refuses the roots of the removed agent and job queues",
		func(subject string) {
			Expect(errors.Is(messaging.ValidateSubject(subject), messaging.ErrUnservedSubject)).To(BeTrue())
		},
		Entry("agent.execute", "agent.execute"), Entry("agent cancel", "agent.a1.cancel"),
		Entry("jobs.new", "jobs.new"), Entry("job progress", "jobs.j1.progress"),
	)

	It("refuses an unknown root", func() {
		Expect(errors.Is(messaging.ValidateSubject("bogus.x"), messaging.ErrUnservedSubject)).To(BeTrue())
	})

	It("serves every subject the constructors in subjects.go build", func() {
		const id = "11111111-2222-3333-4444-555555555555"
		// When you add a subject constant or constructor, add it here too.
		subjects := []string{
			messaging.SubjectMCPToolExecute, messaging.SubjectMCPDiscovery,
			messaging.SubjectGalleryOpStart, messaging.SubjectGalleryOpEnd,
			messaging.SubjectCacheInvalidateModels,
			messaging.SubjectCacheInvalidateBackends,
			messaging.SubjectPrefixCacheObserve, messaging.SubjectPrefixCacheInvalidate,
			messaging.SubjectPrefixCachePressure, messaging.SubjectPrefixCacheResidency,
			messaging.SubjectGalleryCancelWildcard, messaging.SubjectGalleryProgressWildcard,
			messaging.SubjectResponseCancelWildcard,
			messaging.SubjectFineTuneProgress(id), messaging.SubjectGalleryProgress(id),
			messaging.SubjectStagingProgress(id),
			messaging.SubjectFineTuneCancel(id), messaging.SubjectGalleryCancel(id),
			messaging.SubjectResponseCancel(id),
			messaging.SubjectCacheInvalidateCollection("c1"), messaging.SubjectSyncStateDelta("s1"),
			messaging.SubjectNodeTelemetry, messaging.SubjectNodeLive,
			messaging.SubjectNodeBackendInstall(id), messaging.SubjectNodeBackendUpgrade(id),
			messaging.SubjectNodeBackendList(id), messaging.SubjectNodeBackendStop(id),
			messaging.SubjectNodeModelStop(id), messaging.SubjectNodeModelOp(id), messaging.SubjectNodeBackendDelete(id),
			messaging.SubjectNodeModelUnload(id), messaging.SubjectNodeModelDelete(id), messaging.SubjectNodeModelPrefetch(id),
			messaging.SubjectNodeModelsRunning(id), messaging.SubjectNodeStop(id),
			messaging.SubjectNodeFilesEnsure(id), messaging.SubjectNodeFilesStage(id),
			messaging.SubjectNodeFilesRelease(id), messaging.SubjectNodeFilesTemp(id),
			messaging.SubjectNodeFilesListDir(id),
			messaging.SubjectNodeBackendInstallProgress(id, "op1"),
		}
		for _, s := range subjects {
			Expect(messaging.ValidateSubject(s)).To(Succeed(), "subject %q", s)
		}
	})
})

var _ = Describe("ValidateBroadcastSubject", func() {
	DescribeTable("accepts the subjects of the broadcast roots",
		func(subject string) {
			Expect(messaging.ValidateBroadcastSubject(subject)).To(Succeed())
		},
		Entry("exact", "gallery.j1.progress"),
		Entry("wildcard", "chats.events.*"),
		Entry("finetune", "finetune.job1.progress"),
	)

	DescribeTable("refuses a control root with the class of an unserved subject",
		func(subject string) {
			err := messaging.ValidateBroadcastSubject(subject)
			Expect(errors.Is(err, messaging.ErrUnservedSubject)).To(BeTrue(), "got %v", err)
			Expect(err.Error()).To(ContainSubstring(subject))
		},
		Entry("nodes", "nodes.n1.backend.stop"),
		Entry("mcp", "mcp.a1.tools"),
	)

	It("keeps every refusal that ValidateSubject makes", func() {
		Expect(errors.Is(messaging.ValidateBroadcastSubject("bogus.x"), messaging.ErrUnservedSubject)).To(BeTrue())
		Expect(errors.Is(messaging.ValidateBroadcastSubject("gallery.>"), messaging.ErrUnsupportedWildcard)).To(BeTrue())
	})
})
