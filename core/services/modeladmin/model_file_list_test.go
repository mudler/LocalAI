package modeladmin_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/modeladmin"
)

var _ = Describe("ListModelFiles", func() {
	var dir, outside string

	write := func(root, rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		Expect(os.MkdirAll(filepath.Dir(p), 0o750)).To(Succeed())
		Expect(os.WriteFile(p, []byte(content), 0o600)).To(Succeed())
	}
	link := func(target, rel string) {
		Expect(os.Symlink(target, filepath.Join(dir, filepath.FromSlash(rel)))).To(Succeed())
	}
	list := func(req modeladmin.ModelFileListRequest) (*modeladmin.ModelFileList, error) {
		return modeladmin.ListModelFiles(context.Background(), dir, req)
	}
	paths := func(res *modeladmin.ModelFileList) []string {
		out := []string{}
		for _, f := range res.Files {
			out = append(out, f.Path)
		}
		return out
	}

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		outside = GinkgoT().TempDir()
		write(dir, "base.gguf", "12345")
		write(dir, "loras/style.safetensors", "123")
		write(dir, "loras/old/ink.safetensors", "1")
		write(outside, "secret.safetensors", "secret")
	})

	It("lists every file with its relative path and size", func() {
		res, err := list(modeladmin.ModelFileListRequest{})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Files).To(Equal([]modeladmin.ModelFileEntry{
			{Path: "base.gguf", Bytes: 5, LoRA: modeladmin.LoRAUnknown},
			{Path: "loras/old/ink.safetensors", Bytes: 1, LoRA: modeladmin.LoRAUnknown},
			{Path: "loras/style.safetensors", Bytes: 3, LoRA: modeladmin.LoRAUnknown},
		}))
		Expect(res.Truncated).To(BeFalse())
	})

	It("lists one folder, with paths relative to the models directory", func() {
		res, err := list(modeladmin.ModelFileListRequest{Folder: "loras/"})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Folder).To(Equal("loras"))
		Expect(paths(res)).To(Equal([]string{"loras/old/ink.safetensors", "loras/style.safetensors"}))
	})

	It("answers an empty list for a folder that does not exist", func() {
		res, err := list(modeladmin.ModelFileListRequest{Folder: "nothing/here"})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Files).To(BeEmpty())
		Expect(res.Files).ToNot(BeNil())
	})

	It("leaves out hidden entries and unfinished downloads", func() {
		write(dir, ".cache/blob", "x")
		write(dir, "loras/.hidden", "x")
		write(dir, "loras/half.safetensors.partial", "x")
		res, err := list(modeladmin.ModelFileListRequest{Folder: "loras"})
		Expect(err).ToNot(HaveOccurred())
		Expect(paths(res)).To(Equal([]string{"loras/old/ink.safetensors", "loras/style.safetensors"}))
	})

	It("truncates at the limit and says so", func() {
		res, err := list(modeladmin.ModelFileListRequest{Limit: 2})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Files).To(HaveLen(2))
		Expect(res.Truncated).To(BeTrue())

		res, err = list(modeladmin.ModelFileListRequest{Limit: 3})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Truncated).To(BeFalse())
	})

	It("caps the limit a request may ask for", func() {
		for i := range modeladmin.MaxModelFileListLimit {
			write(dir, fmt.Sprintf("many/%04d.bin", i), "")
		}
		res, err := list(modeladmin.ModelFileListRequest{Limit: modeladmin.MaxModelFileListLimit * 2})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Files).To(HaveLen(modeladmin.MaxModelFileListLimit))
		Expect(res.Truncated).To(BeTrue())

		res, err = list(modeladmin.ModelFileListRequest{})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Files).To(HaveLen(modeladmin.DefaultModelFileListLimit))
	})

	DescribeTable("refuses a bad request",
		func(req modeladmin.ModelFileListRequest, want string) {
			_, err := list(req)
			Expect(err).To(MatchError(modeladmin.ErrModelFileInvalid))
			Expect(err.Error()).To(ContainSubstring(want))
		},
		Entry("absolute folder", modeladmin.ModelFileListRequest{Folder: "/etc"}, "not absolute"),
		Entry("parent segment", modeladmin.ModelFileListRequest{Folder: "loras/../.."}, "must not contain .."),
		Entry("backslash parent segment", modeladmin.ModelFileListRequest{Folder: `..\x`}, "must not contain .."),
		Entry("dot segment", modeladmin.ModelFileListRequest{Folder: ".cache"}, "must not start with a dot"),
		Entry("a file", modeladmin.ModelFileListRequest{Folder: "base.gguf"}, "not a folder"),
		Entry("negative limit", modeladmin.ModelFileListRequest{Limit: -1}, "limit"),
	)

	It("does not follow a symbolic link out of the models directory", func() {
		link(outside, "escape")
		link(filepath.Join(outside, "secret.safetensors"), "loras/leak.safetensors")

		res, err := list(modeladmin.ModelFileListRequest{})
		Expect(err).ToNot(HaveOccurred())
		Expect(paths(res)).To(Equal([]string{"base.gguf", "loras/old/ink.safetensors", "loras/style.safetensors"}))

		for _, folder := range []string{"escape", "escape/missing"} {
			_, err = list(modeladmin.ModelFileListRequest{Folder: folder})
			Expect(err).To(MatchError(modeladmin.ErrPathNotTrusted), folder)
		}
	})

	It("follows a symbolic link that stays inside the models directory", func() {
		link(filepath.Join(dir, "loras"), "adapters")
		link(filepath.Join(dir, "base.gguf"), "loras/alias.gguf")

		res, err := list(modeladmin.ModelFileListRequest{Folder: "adapters"})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Files).To(ContainElements(
			modeladmin.ModelFileEntry{Path: "adapters/alias.gguf", Bytes: 5, LoRA: modeladmin.LoRAUnknown},
			modeladmin.ModelFileEntry{Path: "adapters/style.safetensors", Bytes: 3, LoRA: modeladmin.LoRAUnknown},
		))
	})
})
