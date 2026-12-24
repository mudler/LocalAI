//go:build !windows

package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/grpc/grpcerrors"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

var _ = Describe("tokenization with the ds4 command line tool", func() {
	var (
		b   *DS4
		log string
	)
	BeforeEach(func() {
		b = NewDS4()
		log = filepath.Join(GinkgoT().TempDir(), "stub.log")
	})
	AfterEach(func() { _ = b.Free() })

	It("returns the ids ds4 --dump-tokens prints for the text it reads from stdin", func() {
		o := stubOptions("ok", map[string]string{"DS4_STUB_LOG": log})
		Expect(b.Load(o)).To(Succeed())

		r, err := b.TokenizeString(&pb.PredictOptions{Prompt: "Hi ☃"})
		Expect(err).ToNot(HaveOccurred())
		Expect(r.Tokens).To(Equal([]int32{72, 105, 32, 9731}))
		Expect(r.Length).To(BeEquivalentTo(4))

		r, err = b.TokenizeString(&pb.PredictOptions{Prompt: ""})
		Expect(err).ToNot(HaveOccurred())
		Expect(r.Tokens).To(BeEmpty())
		Expect(r.Length).To(BeEquivalentTo(0))

		s, _ := os.ReadFile(log)
		Expect(string(s)).To(ContainSubstring("cli -m " + o.ModelFile + " --dump-tokens --raw-prompt --prompt-file /dev/stdin\n"))
	})

	It("leaves the expert profile to ds4-server, out of the ds4 tool's environment", func() {
		o := stubOptions("ok", map[string]string{"DS4_STUB_LOG": log, "DS4_EXPERT_PROFILE": "from-the-model.json"}, "expert_profile_path:profile.json")
		Expect(b.Load(o)).To(Succeed())
		_, err := b.TokenizeString(&pb.PredictOptions{Prompt: "Hi"})
		Expect(err).ToNot(HaveOccurred())

		s, _ := os.ReadFile(log)
		Expect(string(s)).To(ContainSubstring("\nprofile " + filepath.Join(filepath.Dir(o.ModelFile), "profile.json") + "\n"))
		Expect(string(s)).To(ContainSubstring("\ncli profile \n"))
	})

	It("runs ds4-server and ds4 through the package's loader when the package has one", func() {
		self, err := os.Executable()
		Expect(err).ToNot(HaveOccurred())
		dir := GinkgoT().TempDir()
		Expect(os.Mkdir(filepath.Join(dir, "lib"), 0o700)).To(Succeed())
		for _, l := range []string{"lib/ld.so", "ds4-server", "ds4"} {
			Expect(os.Symlink(self, filepath.Join(dir, l))).To(Succeed())
		}
		oldServer, oldCLI := serverProgram, cliProgram
		DeferCleanup(func() { serverProgram, cliProgram = oldServer, oldCLI })
		serverProgram, cliProgram = filepath.Join(dir, "ds4-server"), filepath.Join(dir, "ds4")

		o := stubOptions("ok", map[string]string{"DS4_STUB_LOG": log})
		Expect(b.Load(o)).To(Succeed())
		_, err = b.TokenizeString(&pb.PredictOptions{Prompt: "Hi"})
		Expect(err).ToNot(HaveOccurred())

		s, _ := os.ReadFile(log)
		Expect(string(s)).To(ContainSubstring("loader " + serverProgram + " --model " + o.ModelFile + " "))
		Expect(string(s)).To(ContainSubstring("loader " + cliProgram + " -m " + o.ModelFile + " --dump-tokens"))
		Expect(strings.Count(string(s), "ldpath "+filepath.Join(dir, "lib"))).To(Equal(2))
	})

	It("works while ds4-server is down", func() {
		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_NORESTART": "1", "DS4_STUB_MARK": filepath.Join(GinkgoT().TempDir(), "crashed")}))).To(Succeed())
		resp, err := http.Post(b.sc.BaseURL()+"/stub/crash", "text/plain", nil)
		if err == nil {
			_ = resp.Body.Close()
		}
		Eventually(b.sc.Done(), 5*time.Second).Should(BeClosed())
		_, _, err = b.ready(context.Background())
		Expect(err).To(HaveOccurred())

		r, err := b.TokenizeString(&pb.PredictOptions{Prompt: "ok"})
		Expect(err).ToNot(HaveOccurred())
		Expect(r.Tokens).To(Equal([]int32{111, 107}))
	})

	It("fails on output that is not a list of ids, and on a failed run, with ds4's last output", func() {
		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_TOKENS": "malformed"}))).To(Succeed())
		_, err := b.TokenizeString(&pb.PredictOptions{Prompt: "Hi"})
		Expect(err).To(MatchError(`ds4: ds4 --dump-tokens printed "[72, 105,", not a list of token ids`))

		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_TOKENS": "fail"}))).To(Succeed())
		_, err = b.TokenizeString(&pb.PredictOptions{Prompt: "Hi"})
		Expect(err).To(MatchError(And(ContainSubstring("ds4: tokenization with ds4 failed: exit status 1"), ContainSubstring("ds4: failed to open the model"))))
		Expect(strings.Contains(err.Error(), "Hi")).To(BeFalse(), "the error carries no prompt text")
	})

	It("needs a loaded model", func() {
		_, err := b.TokenizeString(&pb.PredictOptions{Prompt: "Hi"})
		Expect(grpcerrors.IsModelNotLoaded(err)).To(BeTrue(), "got %v", err)
		Expect(b.Load(stubOptions("ok", nil))).To(Succeed())
		Expect(b.Free()).To(Succeed())
		_, err = b.TokenizeString(&pb.PredictOptions{Prompt: "Hi"})
		Expect(grpcerrors.IsModelNotLoaded(err)).To(BeTrue(), "got %v", err)
	})
})
