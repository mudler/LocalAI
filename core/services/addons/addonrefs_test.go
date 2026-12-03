// SPDX-License-Identifier: MIT
package addons_test

import (
	"bufio"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The host discovers add-ons from their manifests: no add-on ID, event type or
// field name of an add-on may appear in core/ or in the React UI, except in
// tests and fixtures. This scan finds string literals that are an add-on ID,
// a declared event type, or have the shape of an event type of an add-on
// (<id>.<word>.<word>). The findings that exist are named, with a reason, in
// testdata/addon-references.txt. The list may only shrink: a finding that is
// not on it fails, an entry with no finding fails, and the number of entries
// may not grow past maxAddonReferences.

// maxAddonReferences is the number of entries of the allowlist. Lower it when
// you remove entries; never raise it.
const maxAddonReferences = 58

const repoRoot = "../../.."

// addonNames reads the IDs and the declared event types of every add-on of
// the repository, the internal test add-ons included.
func addonNames() (ids, types []string) {
	GinkgoHelper()
	var files []string
	for _, pattern := range []string{"addons/*/manifest.json", "addons/internal/*/manifest.json"} {
		m, err := filepath.Glob(filepath.Join(repoRoot, pattern))
		Expect(err).NotTo(HaveOccurred())
		files = append(files, m...)
	}
	Expect(files).NotTo(BeEmpty())
	for _, f := range files {
		raw, err := os.ReadFile(f)
		Expect(err).NotTo(HaveOccurred())
		var m struct {
			ID           string `json:"id"`
			Capabilities struct {
				Events []struct {
					Type string `json:"type"`
				} `json:"events"`
			} `json:"capabilities"`
		}
		Expect(json.Unmarshal(raw, &m)).To(Succeed(), f)
		ids = append(ids, m.ID)
		for _, e := range m.Capabilities.Events {
			types = append(types, e.Type)
		}
	}
	return ids, types
}

// referenceMatcher reports whether a literal names an add-on.
func referenceMatcher(ids, types []string) func(string) bool {
	var quoted []string
	for _, id := range ids {
		quoted = append(quoted, regexp.QuoteMeta(id))
	}
	shape := regexp.MustCompile(`^(` + strings.Join(quoted, "|") + `)\.[a-z][a-z0-9_-]*\.[a-z][a-z0-9_.-]*$`)
	return func(s string) bool {
		return slices.Contains(ids, s) || slices.Contains(types, s) || shape.MatchString(s)
	}
}

// fixturePath reports whether a path is a test or a fixture: a test file, or
// a directory of test helpers (testdata, testutil, or a name that ends in
// "test", such as storetest).
func fixturePath(rel string) bool {
	base := filepath.Base(rel)
	if strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") {
		return true
	}
	for _, seg := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
		if seg == "testdata" || seg == "testutil" || seg == "__tests__" || seg == "e2e" || strings.HasSuffix(seg, "test") {
			return true
		}
	}
	return false
}

var jsLiteral = regexp.MustCompile(`'((?:[^'\\\n]|\\.)*)'|"((?:[^"\\\n]|\\.)*)"|` + "`([^`$]*)`")
var jsBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

// scanAddonReferences returns "path literal" for every finding.
func scanAddonReferences(match func(string) bool) map[string]bool {
	GinkgoHelper()
	found := map[string]bool{}
	fset := token.NewFileSet()
	walk := func(dir string, take func(rel string) bool, scan func(path, rel string)) {
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if n := d.Name(); n == "node_modules" || n == "dist" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(repoRoot, path)
			rel = filepath.ToSlash(rel)
			if take(rel) && !fixturePath(rel) {
				scan(path, rel)
			}
			return nil
		})
		Expect(err).NotTo(HaveOccurred())
	}
	walk("core", func(rel string) bool { return strings.HasSuffix(rel, ".go") }, func(path, rel string) {
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		Expect(err).NotTo(HaveOccurred(), rel)
		imports := map[*ast.BasicLit]bool{}
		for _, im := range f.Imports {
			imports[im.Path] = true
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || imports[lit] {
				return true
			}
			if v, err := strconv.Unquote(lit.Value); err == nil && match(v) {
				found[rel+" "+v] = true
			}
			return true
		})
	})
	jsFile := regexp.MustCompile(`\.(js|jsx|ts|tsx|mjs)$`)
	walk("core/http/react-ui/src", func(rel string) bool { return jsFile.MatchString(rel) }, func(path, rel string) {
		raw, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		src := jsBlockComment.ReplaceAllString(string(raw), "")
		for _, line := range strings.Split(src, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") || strings.HasPrefix(strings.TrimSpace(line), "*") {
				continue
			}
			for _, m := range jsLiteral.FindAllStringSubmatch(line, -1) {
				for _, v := range m[1:] {
					if v != "" && match(v) {
						found[rel+" "+v] = true
					}
				}
			}
		}
	})
	return found
}

// readAllowlist reads "path literal # reason" lines. Every entry needs a
// reason.
func readAllowlist() map[string]string {
	GinkgoHelper()
	f, err := os.Open("testdata/addon-references.txt")
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = f.Close() }()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		entry, reason, ok := strings.Cut(line, "#")
		entry, reason = strings.TrimSpace(entry), strings.TrimSpace(reason)
		Expect(ok && reason != "").To(BeTrue(), "the allowlist entry %q needs a reason after #", line)
		Expect(out).NotTo(HaveKey(entry), "the allowlist names %q twice", entry)
		out[entry] = reason
	}
	Expect(sc.Err()).NotTo(HaveOccurred())
	return out
}

var _ = Describe("add-on references in the host", func() {
	It("names no add-on ID or event type in core/ or the React UI beyond the shrinking allowlist", func() {
		ids, types := addonNames()
		found := scanAddonReferences(referenceMatcher(ids, types))
		allow := readAllowlist()
		var stray, stale []string
		for k := range found {
			if _, ok := allow[k]; !ok {
				stray = append(stray, k)
			}
		}
		for k := range allow {
			if !found[k] {
				stale = append(stale, k)
			}
		}
		slices.Sort(stray)
		slices.Sort(stale)
		Expect(stray).To(BeEmpty(), "these name an add-on in the host: read it from the add-on's manifest (the automations catalog, the event declarations) instead")
		Expect(stale).To(BeEmpty(), "these allowlist entries match nothing any more: remove them and lower maxAddonReferences")
		Expect(len(allow)).To(BeNumerically("<=", maxAddonReferences), "the allowlist may only shrink")
	})

	It("catches an ID, a declared event type and the shape of a new event type, and nothing else", func() {
		match := referenceMatcher([]string{"notes", "home-assistant"}, []string{"notes.item.created"})
		for _, s := range []string{"notes", "notes.item.created", "notes.message.received", "home-assistant.entity.changed"} {
			Expect(match(s)).To(BeTrue(), s)
		}
		for _, s := range []string{"note", "notes.json", "github.com/x/y", "my notes", "notes:42", "Notes"} {
			Expect(match(s)).To(BeFalse(), s)
		}
	})

	It("treats tests and fixtures as out of scope", func() {
		Expect(fixturePath("core/services/studio/x_test.go")).To(BeTrue())
		Expect(fixturePath("core/services/studio/store/storetest/contract.go")).To(BeTrue())
		Expect(fixturePath("core/http/react-ui/src/utils/x.test.js")).To(BeTrue())
		Expect(fixturePath("core/services/studio/triggerhook.go")).To(BeFalse())
	})
})
