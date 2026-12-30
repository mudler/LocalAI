package application

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/storage"
)

var _ = Describe("the object store of the prompt cache cluster copy", func() {
	var (
		ctx     = context.Background()
		cfg     config.DistributedConfig
		staging storage.ObjectStore
	)

	BeforeEach(func() {
		cfg = config.DistributedConfig{
			StorageURL: "http://staging.invalid", StorageBucket: "staging", StorageRegion: "eu-south-1",
			StorageAccessKey: "worker", StorageSecretKey: "worker",
		}
		var err error
		staging, err = storage.NewS3Store(ctx, storage.S3Config{Endpoint: cfg.StorageURL, Bucket: cfg.StorageBucket, ForcePathStyle: true})
		Expect(err).NotTo(HaveOccurred())
	})
	url := func() string {
		GinkgoHelper()
		s, err := promptCacheObjects(ctx, cfg, staging)
		Expect(err).NotTo(HaveOccurred())
		p, ok := s.(storage.Presigner)
		Expect(ok).To(BeTrue())
		u, err := p.PresignGet(ctx, "prompt-cache/x", time.Minute)
		Expect(err).NotTo(HaveOccurred())
		return u
	}

	It("is the one of the file staging by default", func() {
		Expect(promptCacheObjects(ctx, cfg, staging)).To(BeIdenticalTo(staging))
	})

	It("is another bucket with the same endpoint and credentials when only the bucket is set", func() {
		cfg.PromptCacheStorage.Bucket = "prompts"
		Expect(url()).To(And(HavePrefix("http://staging.invalid/prompts/prompt-cache/x?"), ContainSubstring("Credential=worker"), ContainSubstring("eu-south-1")))
	})

	It("uses the credentials of its own", func() {
		cfg.PromptCacheStorage = config.PromptCacheStorage{
			URL: "http://prompts.invalid", Bucket: "prompts", Region: "us-east-1", AccessKey: "frontend", SecretKey: "secret",
		}
		Expect(url()).To(And(HavePrefix("http://prompts.invalid/prompts/prompt-cache/x?"), ContainSubstring("Credential=frontend"), ContainSubstring("us-east-1")))
	})
})
