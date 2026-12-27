package modeladmin_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/modeladmin"
)

var _ = Describe("InstallModelFile", func() {
	var (
		dir     string
		fetched []string
		fetcher modeladmin.ModelFileFetcher
		probed  int64
		payload string
	)

	const goodURI = "https://huggingface.co/o/r/resolve/main/lora.safetensors"

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		fetched = nil
		probed = 5
		payload = "hello"
		fetcher = modeladmin.ModelFileFetcher{
			Probe: func(_ context.Context, u string) (string, int64, error) { return u + "?final=1", probed, nil },
			Fetch: func(_ context.Context, u, dest, _ string) error {
				fetched = append(fetched, u)
				return os.WriteFile(dest, []byte(payload), 0o600)
			},
		}
	})

	install := func(req modeladmin.ModelFileRequest) (*modeladmin.ModelFileResult, error) {
		return modeladmin.InstallModelFile(context.Background(), dir, req, fetcher)
	}

	It("writes the file under the models directory and reports size and digest", func() {
		res, err := install(modeladmin.ModelFileRequest{URI: goodURI, Path: "loras/lora.safetensors"})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Path).To(Equal("loras/lora.safetensors"))
		Expect(res.Bytes).To(Equal(int64(5)))
		Expect(res.SHA256).To(Equal("2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"))
		Expect(filepath.Join(dir, "loras", "lora.safetensors")).To(BeARegularFile())
		Expect(fetched).To(Equal([]string{goodURI + "?final=1"}))
	})

	DescribeTable("refuses a bad request before any network call",
		func(req modeladmin.ModelFileRequest, want string) {
			_, err := install(req)
			Expect(err).To(MatchError(modeladmin.ErrModelFileInvalid))
			Expect(err.Error()).To(ContainSubstring(want))
			Expect(fetched).To(BeEmpty())
		},
		Entry("empty uri", modeladmin.ModelFileRequest{Path: "a.safetensors"}, "uri is required"),
		Entry("http", modeladmin.ModelFileRequest{URI: "http://example.com/a.safetensors", Path: "a.safetensors"}, "must use https"),
		Entry("file scheme", modeladmin.ModelFileRequest{URI: "file:///etc/passwd", Path: "a.safetensors"}, "must use https"),
		Entry("credentials in uri", modeladmin.ModelFileRequest{URI: "https://u:p@example.com/a.safetensors", Path: "a.safetensors"}, "credentials"),
		Entry("absolute path", modeladmin.ModelFileRequest{URI: goodURI, Path: "/etc/a.safetensors"}, "not absolute"),
		Entry("windows absolute path", modeladmin.ModelFileRequest{URI: goodURI, Path: "\\evil\\a.safetensors"}, "not absolute"),
		Entry("parent segment", modeladmin.ModelFileRequest{URI: goodURI, Path: "../a.safetensors"}, "must not contain .."),
		Entry("embedded parent segment", modeladmin.ModelFileRequest{URI: goodURI, Path: "loras/../../a.safetensors"}, "must not contain .."),
		Entry("hidden segment", modeladmin.ModelFileRequest{URI: goodURI, Path: ".hidden/a.safetensors"}, "start with a dot"),
		Entry("empty path", modeladmin.ModelFileRequest{URI: goodURI}, "path is required"),
		Entry("config extension", modeladmin.ModelFileRequest{URI: goodURI, Path: "model.yaml"}, "must end in one of"),
		Entry("no extension", modeladmin.ModelFileRequest{URI: goodURI, Path: "loras/a"}, "must end in one of"),
		Entry("bad digest", modeladmin.ModelFileRequest{URI: goodURI, Path: "a.safetensors", SHA256: "xyz"}, "64 hex"),
		Entry("negative cap", modeladmin.ModelFileRequest{URI: goodURI, Path: "a.safetensors", MaxBytes: -1}, "negative"),
		Entry("cap above the ceiling", modeladmin.ModelFileRequest{URI: goodURI, Path: "a.safetensors", MaxBytes: modeladmin.MaxModelFileMaxBytes + 1}, "at most"),
	)

	It("refuses an existing file unless overwrite is set", func() {
		target := filepath.Join(dir, "a.safetensors")
		Expect(os.WriteFile(target, []byte("old"), 0o600)).To(Succeed())
		_, err := install(modeladmin.ModelFileRequest{URI: goodURI, Path: "a.safetensors"})
		Expect(errors.Is(err, modeladmin.ErrModelFileExists)).To(BeTrue())
		b, _ := os.ReadFile(target)
		Expect(string(b)).To(Equal("old"))

		_, err = install(modeladmin.ModelFileRequest{URI: goodURI, Path: "a.safetensors", Overwrite: true})
		Expect(err).ToNot(HaveOccurred())
		b, _ = os.ReadFile(target)
		Expect(string(b)).To(Equal("hello"))
	})

	It("refuses a source larger than the cap before downloading", func() {
		probed = 100
		_, err := install(modeladmin.ModelFileRequest{URI: goodURI, Path: "a.safetensors", MaxBytes: 10})
		Expect(errors.Is(err, modeladmin.ErrModelFileTooLarge)).To(BeTrue())
		Expect(fetched).To(BeEmpty())
	})

	It("removes a file that turns out larger than the cap", func() {
		payload = strings.Repeat("x", 50)
		_, err := install(modeladmin.ModelFileRequest{URI: goodURI, Path: "a.safetensors", MaxBytes: 10})
		Expect(errors.Is(err, modeladmin.ErrModelFileTooLarge)).To(BeTrue())
		Expect(filepath.Join(dir, "a.safetensors")).NotTo(BeAnExistingFile())
	})

	It("refuses to write through a symbolic link that leaves the models directory", func() {
		outside := GinkgoT().TempDir()
		Expect(os.Symlink(outside, filepath.Join(dir, "escape"))).To(Succeed())
		_, err := install(modeladmin.ModelFileRequest{URI: goodURI, Path: "escape/a.safetensors"})
		Expect(errors.Is(err, modeladmin.ErrPathNotTrusted)).To(BeTrue())
		Expect(fetched).To(BeEmpty())
		Expect(filepath.Join(outside, "a.safetensors")).NotTo(BeAnExistingFile())
	})

	It("passes the digest to the downloader in lower case", func() {
		var gotSHA string
		fetcher.Fetch = func(_ context.Context, _, dest, sha string) error {
			gotSHA = sha
			return os.WriteFile(dest, []byte("hello"), 0o600)
		}
		_, err := install(modeladmin.ModelFileRequest{URI: goodURI, Path: "a.safetensors", SHA256: strings.ToUpper(strings.Repeat("ab", 32))})
		Expect(err).ToNot(HaveOccurred())
		Expect(gotSHA).To(Equal(strings.Repeat("ab", 32)))
	})

	It("surfaces a probe failure and writes nothing", func() {
		fetcher.Probe = func(context.Context, string) (string, int64, error) { return "", 0, errors.New("not public") }
		_, err := install(modeladmin.ModelFileRequest{URI: goodURI, Path: "a.safetensors"})
		Expect(err).To(MatchError(ContainSubstring("not public")))
		Expect(fetched).To(BeEmpty())
	})

	It("refuses a loopback or private host with the default probe", func() {
		for _, u := range []string{"https://127.0.0.1/a.safetensors", "https://localhost/a.safetensors", "https://10.0.0.5/a.safetensors", "https://169.254.169.254/a.safetensors"} {
			_, err := modeladmin.InstallModelFile(context.Background(), dir, modeladmin.ModelFileRequest{URI: u, Path: "a.safetensors"}, modeladmin.ModelFileFetcher{})
			Expect(err).To(MatchError(modeladmin.ErrModelFileInvalid), u)
		}
	})
})
