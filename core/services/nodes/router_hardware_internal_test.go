package nodes

import (
	"github.com/mudler/LocalAI/core/config"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("applyNodeHardwareDefaults", func() {
	It("raises a managed default batch on a shared-memory Blackwell node with headroom", func() {
		opts := &pb.ModelOptions{NBatch: config.DefaultPhysicalBatch, BatchManaged: true, ContextSize: 8192}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "12.1", TotalVRAM: 119 << 30, UnifiedMemory: true}, "llama-cpp")
		Expect(opts.NBatch).To(BeEquivalentTo(config.BlackwellPhysicalBatch))
	})

	It("keeps the default batch on a discrete Blackwell node", func() {
		opts := &pb.ModelOptions{NBatch: config.DefaultPhysicalBatch, BatchManaged: true, ContextSize: 8192}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "12.0", TotalVRAM: 32 << 30}, "llama-cpp")
		Expect(opts.NBatch).To(BeEquivalentTo(config.DefaultPhysicalBatch))
	})

	It("keeps the default batch when a large context would overflow the node", func() {
		// Regression guard for issue #10485 on the distributed path.
		opts := &pb.ModelOptions{NBatch: config.DefaultPhysicalBatch, BatchManaged: true, ContextSize: 204800}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "12.0", TotalVRAM: 16 << 30}, "llama-cpp")
		Expect(opts.NBatch).To(BeEquivalentTo(config.DefaultPhysicalBatch))
	})

	It("resets a Blackwell guess on a non-Blackwell node", func() {
		// frontend (Blackwell) guessed high, but the selected node is not Blackwell
		opts := &pb.ModelOptions{NBatch: config.BlackwellPhysicalBatch, BatchManaged: true}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "9.0"}, "llama-cpp")
		Expect(opts.NBatch).To(BeEquivalentTo(config.DefaultPhysicalBatch))
	})

	It("never overrides an explicit batch that equals a managed value", func() {
		// batch: 2048 set by the user must reach llama.cpp as n_batch 2048 on a
		// node that would otherwise default to 512.
		opts := &pb.ModelOptions{NBatch: config.BlackwellPhysicalBatch}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "9.0"}, "llama-cpp")
		Expect(opts.NBatch).To(BeEquivalentTo(config.BlackwellPhysicalBatch))
	})

	It("never overrides an explicit (non-managed) batch", func() {
		opts := &pb.ModelOptions{NBatch: 1024}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "12.1"}, "llama-cpp")
		Expect(opts.NBatch).To(BeEquivalentTo(int32(1024)))
	})

	It("counts the recurrent state of a hybrid model on the selected node", func() {
		saved := recurrentStateOf
		DeferCleanup(func() { recurrentStateOf = saved })
		recurrentStateOf = func(path string) uint64 {
			Expect(path).To(Equal("/models/hybrid.gguf"))
			return 1200 << 20 // a large hybrid: 1.2 GiB per slot
		}
		opts := &pb.ModelOptions{ModelFile: "/models/hybrid.gguf", ContextSize: 4096}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "8.9", TotalVRAM: 16 << 30, TotalRAM: 32 << 30}, "llama-cpp")
		// 4 slots of state do not fit a quarter of 16 GiB: two do. The checkpoints of
		// both slots get a quarter of the node's 32 GiB: 8 GiB / (2 x 1.2 GiB) is 3,
		// raised to the floor of 4.
		Expect(opts.Options).To(Equal([]string{"parallel:2", "n_ctx_checkpoints:4"}))
	})

	It("leaves a model without a recurrent state as before", func() {
		saved := recurrentStateOf
		DeferCleanup(func() { recurrentStateOf = saved })
		recurrentStateOf = func(string) uint64 { return 0 }
		opts := &pb.ModelOptions{ModelFile: "/models/dense.gguf", ContextSize: 4096}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "8.9", TotalVRAM: 16 << 30, TotalRAM: 32 << 30}, "llama-cpp")
		Expect(opts.Options).To(Equal([]string{"parallel:4"}))
	})

	It("adds a VRAM-scaled parallel option for the selected node", func() {
		// frontend may have had no GPU (no parallel option); the node has a big GPU
		opts := &pb.ModelOptions{NBatch: config.DefaultPhysicalBatch}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "12.1", TotalVRAM: 119 << 30}, "llama-cpp")
		Expect(opts.Options).To(ContainElement("parallel:8"))
	})

	It("pins one slot when a large context already fills the node device", func() {
		// Regression guard for issue #10485: a 16 GiB node with a ~200k context
		// is a tight single-model fit — the slot scratch would tip it into OOM.
		// parallel:1 keeps the backend's paged serving default (8 slots) out.
		opts := &pb.ModelOptions{NBatch: config.DefaultPhysicalBatch, BatchManaged: true, ContextSize: 204800}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "12.0", TotalVRAM: 16 << 30}, "llama-cpp")
		Expect(opts.Options).To(Equal([]string{"parallel:1"}))
	})

	It("never overrides an explicit parallel option on the node path", func() {
		opts := &pb.ModelOptions{NBatch: config.DefaultPhysicalBatch, Options: []string{"parallel:2"}}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "12.1", TotalVRAM: 119 << 30}, "llama-cpp")
		Expect(opts.Options).To(Equal([]string{"parallel:2"}))
	})

	It("adds no parallel option for a non-llama backend on the node path", func() {
		// parallel is a llama.cpp option string; a backend that strictly validates
		// options (e.g. longcat-video) rejects it. The node-tuning path must gate
		// it by backend just like the single-host config path does.
		opts := &pb.ModelOptions{NBatch: config.DefaultPhysicalBatch}
		applyNodeHardwareDefaults(opts, &BackendNode{GPUComputeCapability: "12.1", TotalVRAM: 119 << 30}, "longcat-video")
		Expect(opts.Options).ToNot(ContainElement(ContainSubstring("parallel")))
	})

	It("no-ops on nil inputs", func() {
		Expect(func() { applyNodeHardwareDefaults(nil, nil, "llama-cpp") }).ToNot(Panic())
	})

	Describe("context size and threads that the frontend chose for itself", func() {
		stubContext := func(want int) *config.HostMemory {
			saved := autoContextSizeForNode
			DeferCleanup(func() { autoContextSizeForNode = saved })
			seen := &config.HostMemory{}
			autoContextSizeForNode = func(path string, hw config.HostMemory, target int) int {
				Expect(path).To(Equal("/models/chat.gguf"))
				Expect(target).To(Equal(16384))
				*seen = hw
				return want
			}
			return seen
		}

		It("sizes an automatic context for the node's GPU", func() {
			seen := stubContext(16384)
			opts := &pb.ModelOptions{ModelFile: "/models/chat.gguf", ContextSize: 4096, AutoContextTarget: 16384}
			applyNodeHardwareDefaults(opts, &BackendNode{TotalVRAM: 10 << 30, TotalRAM: 32 << 30}, "llama-cpp")
			Expect(opts.ContextSize).To(BeEquivalentTo(16384))
			Expect(*seen).To(Equal(config.HostMemory{PerDeviceVRAM: 10 << 30, SystemRAM: 32 << 30}))
		})

		It("sizes it against the node's VRAM budget", func() {
			seen := stubContext(8192)
			opts := &pb.ModelOptions{ModelFile: "/models/chat.gguf", ContextSize: 4096, AutoContextTarget: 16384}
			applyNodeHardwareDefaults(opts, &BackendNode{TotalVRAM: 24 << 30, VRAMBudgetBytes: 8 << 30, TotalRAM: 32 << 30}, "llama-cpp")
			Expect(seen.PerDeviceVRAM).To(BeEquivalentTo(uint64(8 << 30)))
			Expect(opts.ContextSize).To(BeEquivalentTo(8192))
		})

		It("never changes a context size the user set", func() {
			stubContext(16384)
			opts := &pb.ModelOptions{ModelFile: "/models/chat.gguf", ContextSize: 4096}
			applyNodeHardwareDefaults(opts, &BackendNode{TotalVRAM: 10 << 30}, "llama-cpp")
			Expect(opts.ContextSize).To(BeEquivalentTo(4096))
		})

		It("keeps the frontend's context when the node reports no memory or the file cannot be read", func() {
			stubContext(0)
			opts := &pb.ModelOptions{ModelFile: "/models/chat.gguf", ContextSize: 4096, AutoContextTarget: 16384}
			applyNodeHardwareDefaults(opts, &BackendNode{TotalVRAM: 10 << 30}, "llama-cpp")
			Expect(opts.ContextSize).To(BeEquivalentTo(4096))

			applyNodeHardwareDefaults(opts, &BackendNode{}, "llama-cpp")
			Expect(opts.ContextSize).To(BeEquivalentTo(4096))
		})

		It("uses the node's default thread count for a default one", func() {
			opts := &pb.ModelOptions{Threads: 32, ThreadsManaged: true}
			applyNodeHardwareDefaults(opts, &BackendNode{DefaultThreads: 6}, "llama-cpp")
			Expect(opts.Threads).To(BeEquivalentTo(6))
		})

		It("never changes a thread count somebody set", func() {
			opts := &pb.ModelOptions{Threads: 32}
			applyNodeHardwareDefaults(opts, &BackendNode{DefaultThreads: 6}, "llama-cpp")
			Expect(opts.Threads).To(BeEquivalentTo(32))
		})

		It("keeps the frontend's threads for a worker that does not report its default", func() {
			opts := &pb.ModelOptions{Threads: 32, ThreadsManaged: true}
			applyNodeHardwareDefaults(opts, &BackendNode{}, "llama-cpp")
			Expect(opts.Threads).To(BeEquivalentTo(32))
		})

		It("still applies with the hardware tuning turned off", func() {
			GinkgoT().Setenv("LOCALAI_DISABLE_HARDWARE_DEFAULTS", "true")
			stubContext(16384)
			opts := &pb.ModelOptions{ModelFile: "/models/chat.gguf", ContextSize: 4096, AutoContextTarget: 16384, Threads: 32, ThreadsManaged: true}
			applyNodeHardwareDefaults(opts, &BackendNode{TotalVRAM: 10 << 30, DefaultThreads: 6}, "llama-cpp")
			Expect(opts.ContextSize).To(BeEquivalentTo(16384))
			Expect(opts.Threads).To(BeEquivalentTo(6))
		})
	})
})
