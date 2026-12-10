// SPDX-License-Identifier: MIT
package nodes

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/reclaim/stagedcollector"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const probeName = workerctl.SharedProbePrefix + "0123456789abcdef01234567" + workerctl.MarkerSuffix

// refusingStager refuses the files whose name ends in suffix.
type refusingStager struct {
	fakeFileStager
	suffix string
	asked  []string
}

func (s *refusingStager) EnsureRemote(ctx context.Context, nodeID, localPath, key string) (string, error) {
	s.asked = append(s.asked, stagingModel(ctx)+" "+filepath.Base(localPath))
	if strings.HasSuffix(localPath, s.suffix) {
		return "", ErrWorkerStorageLimit
	}
	return "/remote/" + key, nil
}

var _ = Describe("Staged models and the storage reclaim of a worker", func() {
	var base, frontendDir, workerDir string

	write := func(path string, size int) {
		GinkgoHelper()
		Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
		Expect(os.WriteFile(path, []byte(strings.Repeat("a", size)), 0o640)).To(Succeed())
	}

	BeforeEach(func() {
		var err error
		base, err = filepath.EvalSymlinks(GinkgoT().TempDir())
		Expect(err).ToNot(HaveOccurred())
		frontendDir = filepath.Join(base, "frontend", "models")
		workerDir = filepath.Join(base, "worker", "models")
		Expect(os.MkdirAll(frontendDir, 0o750)).To(Succeed())
		Expect(os.MkdirAll(workerDir, 0o750)).To(Succeed())
	})

	answerer := func(pinned map[string]bool) StagedModelAnswerer {
		return StagedModelAnswerer{
			Replicas: func(context.Context, string) ([]NodeModel, error) { return nil, nil },
			Config: func(name string) (config.ModelConfig, bool) {
				p := pinned[name]
				return config.ModelConfig{Name: name, Pinned: &p}, name != "unknown"
			},
			ModelsPath: frontendDir,
		}
	}

	Describe("over the HTTP file transfer", func() {
		var (
			stager *HTTPFileStager
			store  *stagedcollector.Store
			now    time.Time
			pinned map[string]bool
		)

		BeforeEach(func() {
			now = time.Now()
			pinned = map[string]bool{}
			var err error
			store, err = stagedcollector.New(stagedcollector.Options{
				ModelsRoot: workerDir,
				StatePath:  filepath.Join(base, "worker", "data", "staged-models.json"),
				NodeID:     "n1",
				Query: func(ctx context.Context, q workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
					return answerer(pinned).Answer(ctx, "n1", q)
				},
				Busy:     func(string) bool { return false },
				Settings: reclaim.Settings{Enabled: true, MaxSize: "300", MinFree: "0"},
				Now:      func() time.Time { return now },
			})
			Expect(err).ToNot(HaveOccurred())

			lis, err := net.Listen("tcp", "127.0.0.1:0")
			Expect(err).ToNot(HaveOccurred())
			addr := lis.Addr().String()
			Expect(lis.Close()).To(Succeed())
			server, err := StartFileTransferServerWithStagedModels(addr, filepath.Join(base, "worker", "staging"), workerDir,
				filepath.Join(base, "worker", "data"), "", 0, nil, nil, nil, store)
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = server.Close() })
			stager = NewHTTPFileStager(func(string) (string, error) { return addr, nil }, "",
				func(string) func(context.Context, string, string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext
				})
			DeferCleanup(stager.Close)
		})

		send := func(model string) (string, error) {
			local := filepath.Join(frontendDir, model+".bin")
			if _, err := os.Stat(local); err != nil {
				write(local, 100)
			}
			ctx := withStagingModel(context.Background(), model)
			mapper := &StagingKeyMapper{TrackingKey: model, FrontendModelsDir: frontendDir}
			return stager.EnsureRemote(ctx, "n1", local, mapper.Key(local))
		}

		It("sends an evicted model again at its next load", func() {
			a, err := send("a")
			Expect(err).ToNot(HaveOccurred())
			Expect(a).To(Equal(filepath.Join(workerDir, "a", "a.bin")))
			now = now.Add(time.Hour)

			// The second model does not fit beside the first.
			write(filepath.Join(frontendDir, "b.bin"), 200)
			_, err = send("b")
			Expect(err).ToNot(HaveOccurred())
			Expect(a).ToNot(BeAnExistingFile())

			now = now.Add(time.Hour)
			again, err := send("a")
			Expect(err).ToNot(HaveOccurred())
			Expect(again).To(Equal(a))
			Expect(os.ReadFile(a)).To(HaveLen(100))
		})

		It("refuses a model that does not fit, without retries", func() {
			a, err := send("a")
			Expect(err).ToNot(HaveOccurred())
			now = now.Add(time.Hour)
			pinned["a"] = true
			write(filepath.Join(frontendDir, "b.bin"), 200)

			start := time.Now()
			_, err = send("b")
			Expect(err).To(MatchError(ErrWorkerStorageLimit))
			Expect(time.Since(start)).To(BeNumerically("<", 10*time.Second))
			Expect(a).To(BeAnExistingFile())
			Expect(filepath.Join(workerDir, "b", "b.bin")).ToNot(BeAnExistingFile())
		})

		It("keeps a model whose files the frontend asked about", func() {
			a, err := send("a")
			Expect(err).ToNot(HaveOccurred())
			now = now.Add(time.Hour)
			// The upload is skipped: only the question reaches the worker.
			_, err = send("a")
			Expect(err).ToNot(HaveOccurred())
			res, _ := store.Enforcer().Reclaim(context.Background(), reclaim.CategoryModels, 250)
			Expect(res.Deleted).To(BeEmpty())
			Expect(a).To(BeAnExistingFile())
		})
	})

	Describe("the answer of a frontend", func() {
		It("reports pins, replicas, idle time and the files it has", func() {
			write(filepath.Join(frontendDir, "sub", "w.bin"), 1)
			a := answerer(map[string]bool{"a": true})
			a.Replicas = func(context.Context, string) ([]NodeModel, error) {
				return []NodeModel{{ModelName: "a", LastUsed: time.Now().Add(-time.Hour)}}, nil
			}
			got, err := a.Answer(context.Background(), "n1", workerctl.StagedModelsQuery{Models: []workerctl.StagedModelsEntry{
				{Model: "a", Files: []string{"sub/w.bin", "gone.bin", "../x"}},
				{Model: "b"},
				{Model: "unknown"},
			}})
			Expect(err).ToNot(HaveOccurred())
			Expect(got.SharedModels).To(BeFalse())
			Expect(got.Models).ToNot(HaveKey("unknown"))
			Expect(got.Models["a"].Pinned).To(BeTrue())
			Expect(got.Models["a"].Active).To(BeTrue())
			Expect(got.Models["a"].Restageable).To(Equal([]string{"sub/w.bin"}))
			Expect(*got.Models["a"].IdleSeconds).To(BeNumerically("~", 3600, 5))
			Expect(got.Models["b"].Active).To(BeFalse())
			Expect(got.Models["b"].IdleSeconds).To(BeNil())
		})

		It("reports shared models in shared-models mode", func() {
			a := answerer(nil)
			a.SharedModels = true
			got, err := a.Answer(context.Background(), "n1", workerctl.StagedModelsQuery{})
			Expect(err).ToNot(HaveOccurred())
			Expect(got.SharedModels).To(BeTrue())
		})

		DescribeTable("finds a probe file below its models directory", func(place func() string, shared bool) {
			name := probeName
			write(filepath.Join(place(), name), 0)
			got, err := answerer(nil).Answer(context.Background(), "n1", workerctl.StagedModelsQuery{Probe: []string{name}})
			Expect(err).ToNot(HaveOccurred())
			Expect(got.SharedModels).To(Equal(shared))
		},
			Entry("at the top", func() string { return frontendDir }, true),
			Entry("deeper", func() string { return filepath.Join(frontendDir, "x", "y") }, true),
			Entry("through a link", func() string {
				Expect(os.Symlink(workerDir, filepath.Join(frontendDir, "linked"))).To(Succeed())
				return workerDir
			}, true),
			Entry("in the directory of the worker only", func() string { return workerDir }, false),
		)
	})

	Describe("the answer to one node", func() {
		It("reports a warm failover target as pinned", func() {
			a := answerer(nil)
			a.Pinned = func() []string { return []string{"warm"} }
			got, err := a.Answer(context.Background(), "n1", workerctl.StagedModelsQuery{Models: []workerctl.StagedModelsEntry{{Model: "warm"}}})
			Expect(err).ToNot(HaveOccurred())
			Expect(got.Models["warm"].Pinned).To(BeTrue())
		})

		It("says that an older worker could share the directory", func() {
			a := answerer(nil)
			a.OlderWorkers = func(context.Context, string) (bool, error) { return true, nil }
			got, err := a.Answer(context.Background(), "n1", workerctl.StagedModelsQuery{})
			Expect(err).ToNot(HaveOccurred())
			Expect(got.OlderWorkers).To(BeTrue())
		})

		It("tells a node about what was staged to it and nothing else", func() {
			write(filepath.Join(frontendDir, "mine.bin"), 1)
			write(filepath.Join(frontendDir, "secret.bin"), 1)
			a := answerer(nil)
			a.Staged = func(context.Context, string) (map[string][]string, error) {
				return map[string][]string{"mine": {"mine.bin"}}, nil
			}
			got, err := a.Answer(context.Background(), "n1", workerctl.StagedModelsQuery{Models: []workerctl.StagedModelsEntry{
				{Model: "mine", Files: []string{"mine.bin", "secret.bin"}},
				{Model: "other", Files: []string{"secret.bin"}},
			}})
			Expect(err).ToNot(HaveOccurred())
			Expect(got.Models).ToNot(HaveKey("other"))
			Expect(got.Models["mine"].Restageable).To(Equal([]string{"mine.bin"}))
		})

		It("looks only for probe files, never for another file of the directory", func() {
			write(filepath.Join(frontendDir, workerctl.SharedProbePrefix+"../secret"), 0)
			write(filepath.Join(frontendDir, workerctl.SharedProbePrefix+"secret"), 0)
			got, err := answerer(nil).Answer(context.Background(), "n1", workerctl.StagedModelsQuery{Probe: []string{workerctl.SharedProbePrefix + "secret"}})
			Expect(err).ToNot(HaveOccurred())
			Expect(got.SharedModels).To(BeFalse())
		})

		It("stops looking when the request is cancelled", func() {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err := answerer(nil).Answer(ctx, "n1", workerctl.StagedModelsQuery{Probe: []string{probeName}})
			Expect(err).To(MatchError(context.Canceled))
		})

		It("says it could not look through a directory that is too large", func() {
			for i := range maxProbeDirs + 1 {
				Expect(os.Mkdir(filepath.Join(frontendDir, fmt.Sprint(i)), 0o750)).To(Succeed())
			}
			got, err := answerer(nil).Answer(context.Background(), "n1", workerctl.StagedModelsQuery{Probe: []string{probeName}})
			Expect(err).ToNot(HaveOccurred())
			Expect(got.ProbeIncomplete).To(BeTrue())
		})
	})

	Describe("the router", func() {
		var (
			router *SmartRouter
			stager *refusingStager
			node   *BackendNode
			opts   *pb.ModelOptions
		)

		BeforeEach(func() {
			write(filepath.Join(frontendDir, "m.gguf"), 1)
			write(filepath.Join(frontendDir, "mm.proj"), 1)
			stager = &refusingStager{}
			router = &SmartRouter{fileStager: stager, stagingTracker: NewStagingTracker()}
			node = &BackendNode{ID: "node-1", Name: "node-1"}
			opts = &pb.ModelOptions{Model: "m.gguf", ModelFile: filepath.Join(frontendDir, "m.gguf"), MMProj: filepath.Join(frontendDir, "mm.proj")}
		})

		It("names the model of every file it stages", func() {
			stager.suffix = "nothing"
			_, err := router.stageModelFiles(context.Background(), node, opts, "my-model")
			Expect(err).ToNot(HaveOccurred())
			Expect(stager.asked).To(ConsistOf("my-model m.gguf", "my-model mm.proj"))
		})

		It("fails the load when an optional file does not fit, and passes the node over", func() {
			stager.suffix = ".proj"
			_, err := router.stageModelFiles(context.Background(), node, opts, "my-model")
			Expect(errors.Is(err, ErrWorkerStorageLimit)).To(BeTrue(), "%v", err)

			ctx := context.Background()
			Expect(router.preferNodesWithRoom(ctx, "my-model", []string{"node-1", "node-2"})).To(Equal([]string{"node-2"}))
			Expect(router.preferNodesWithRoom(ctx, "my-model", []string{"node-1"})).To(Equal([]string{"node-1"}))
			Expect(router.preferNodesWithRoom(ctx, "other", []string{"node-1", "node-2"})).To(HaveLen(2))
		})
	})

	It("counts what a worker can reclaim as disk headroom", func() {
		full := BackendNode{Name: "full", TotalDisk: 100, AvailableDisk: 10}
		Expect(nodesWithDiskHeadroom([]BackendNode{full}, 50)).To(BeEmpty())
		full.ReclaimableDisk = 40
		Expect(nodesWithDiskHeadroom([]BackendNode{full}, 50)).To(HaveLen(1))
	})

	It("does not retry a storage refusal", func() {
		Expect(isTransientError(errors.Join(ErrWorkerStorageLimit, errors.New("connection reset"), http.ErrHandlerTimeout))).To(BeFalse())
	})
})
