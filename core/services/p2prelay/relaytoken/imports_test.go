package relaytoken_test

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The issuer service that mints tokens imports this package, so it must
// pull in nothing but the standard library.
var _ = Describe("import boundary", func() {
	It("lets the package import only the standard library", func() {
		files, err := filepath.Glob("*.go")
		Expect(err).ToNot(HaveOccurred())
		Expect(files).ToNot(BeEmpty())
		fset := token.NewFileSet()
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			parsed, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
			Expect(err).ToNot(HaveOccurred())
			for _, imp := range parsed.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				Expect(err).ToNot(HaveOccurred())
				first, _, _ := strings.Cut(path, "/")
				Expect(first).ToNot(ContainSubstring("."), "%s imports %s", f, path)
			}
		}
	})
})
