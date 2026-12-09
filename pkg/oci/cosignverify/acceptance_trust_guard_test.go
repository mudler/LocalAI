// SPDX-License-Identifier: MIT
package cosignverify_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// acceptanceTag replaces the public Sigstore trust with a file named by an
// environment variable. Only the acceptance suites may build with it.
const acceptanceTag = "localai_acceptance_trust"

// tagUsers are the only places that may name the tag: the files it builds, the
// suite that builds it, and the page that explains it.
var tagUsers = []string{
	"pkg/oci/cosignverify/",
	"core/services/addons/brandlayer/remote_acceptance.go",
	"tests/addons/distribution/",
	"docs/content/addons/testing.md",
}

// buildConfig reports whether a file can decide how a binary is built or
// released.
func buildConfig(rel string) bool {
	base := filepath.Base(rel)
	switch {
	case base == "Makefile", strings.HasSuffix(base, ".mk"), strings.HasPrefix(base, "Dockerfile"),
		strings.HasSuffix(base, ".Dockerfile"), strings.HasPrefix(base, ".goreleaser"), base == "Earthfile":
		return true
	case strings.HasSuffix(base, ".sh"), strings.HasSuffix(base, ".nix"), strings.HasSuffix(base, ".go"):
		return true
	case strings.HasSuffix(base, ".yml"), strings.HasSuffix(base, ".yaml"), strings.HasSuffix(base, ".json"):
		return strings.HasPrefix(rel, ".github/") || strings.HasPrefix(rel, "scripts/") || !strings.Contains(rel, "/")
	}
	return false
}

// tagNamedIn lists the build and release files under root, other than the
// allowed ones, that name the acceptance tag.
func tagNamedIn(root string) []string {
	var hits []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".cache", ".superpowers":
				return filepath.SkipDir
			}
			return nil
		}
		if !buildConfig(rel) {
			return nil
		}
		for _, allowed := range tagUsers {
			if strings.HasPrefix(rel, allowed) {
				return nil
			}
		}
		raw, err := os.ReadFile(p) // #nosec G304 -- files of this repository
		if err == nil && bytes.Contains(raw, []byte(acceptanceTag)) {
			hits = append(hits, rel)
		}
		return nil
	})
	return hits
}

var _ = Describe("the acceptance trust build tag", func() {
	It("is named by no build or release file of the repository", func() {
		root, err := filepath.Abs(filepath.Join("..", "..", ".."))
		Expect(err).NotTo(HaveOccurred())
		Expect(filepath.Join(root, "go.mod")).To(BeAnExistingFile())
		Expect(tagNamedIn(root)).To(BeEmpty(), "only the acceptance suites may build with -tags %s", acceptanceTag)
	})

	It("is found when a build file names it", func() {
		root := GinkgoT().TempDir()
		Expect(os.MkdirAll(filepath.Join(root, ".github", "workflows"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(root, "Makefile"), []byte("GO_TAGS+="+acceptanceTag+"\n"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(root, ".github", "workflows", "release.yml"), []byte("run: go build -tags auth,"+acceptanceTag+"\n"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(root, "README.md"), []byte(acceptanceTag), 0o600)).To(Succeed())
		Expect(tagNamedIn(root)).To(ConsistOf("Makefile", ".github/workflows/release.yml"))
	})

	It("is not in this test binary, so a default build trusts public Sigstore", func() {
		Expect(cosignverify.AcceptanceTrustBuild).To(BeFalse())
	})
})
