package inproc

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

type purgeRecorder struct {
	promptcachesvc.Nodes
	scopes []promptcachesvc.Scope
}

func (r *purgeRecorder) PromptCacheEnabled() bool               { return true }
func (r *purgeRecorder) PromptCacheNodes() promptcachesvc.Nodes { return r }
func (r *purgeRecorder) Purge(_ context.Context, s promptcachesvc.Scope) (pc.Result, error) {
	r.scopes = append(r.scopes, s)
	return pc.Result{Files: 1, Bytes: 10}, nil
}

var _ = Describe("inproc.Client ClearPromptCache of a failover chain", func() {
	It("clears the cache of every target, with or without parameters.model", func() {
		dir := GinkgoT().TempDir()
		for name, body := range map[string]string{
			"named":  "backend: llama-cpp\n",
			"file":   "backend: llama-cpp\nparameters:\n  model: weights.gguf\n",
			"off":    "backend: llama-cpp\ndisabled: true\n",
			"second": "alias: file\n",
			"chain":  "failover:\n  targets:\n    - model: named\n    - model: second\n    - model: off\n",
		} {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte("name: "+name+"\n"+body), 0o600)).To(Succeed())
		}
		cl := config.NewModelConfigLoader(dir)
		Expect(cl.LoadModelConfigsFromPath(dir)).To(Succeed())
		rec := &purgeRecorder{}
		c := &Client{ConfigLoader: cl, PromptCache: rec}

		res, err := c.ClearPromptCache(context.Background(), "chain")
		Expect(err).ToNot(HaveOccurred())
		Expect(rec.scopes).To(ConsistOf(
			promptcachesvc.ModelScope("named"),
			promptcachesvc.ModelScope("weights.gguf"),
			promptcachesvc.ModelScope("off"),
		))
		Expect(res.Files).To(BeNumerically("==", 3))
	})
})
