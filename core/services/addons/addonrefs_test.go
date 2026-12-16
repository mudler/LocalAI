// SPDX-License-Identifier: MIT
package addons_test

import (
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
// tests and fixtures. The scan below finds string literals that are an add-on
// ID, a declared event type, or have the shape of an event type of an add-on
// (<id>.<word>.<word>). Two lists excuse a finding, as the providerguard
// guard does, and both are exact ("path", "literal"):
//
//   - allowed: the literal is not the add-on (an ordinary word, a third-party
//     service, a feature that happens to equal an ID).
//   - knownDebt: the literal is an add-on specific that still has to go. Each
//     entry says what removes it.
//
// The lists may only shrink: a finding that no entry excuses fails, an entry
// with no finding fails, and the two together may not grow past
// maxAddonReferences. The cap is not a budget to spend: a silent cap bump
// excuses a new special case instead of fixing it.

// entry excuses the findings of one file whose string literal it lists.
type entry struct{ file, lit, why string }

// debt is an entry for an add-on specific that is still in the code.
type debt struct {
	entry
	removedBy string
}

// maxAddonReferences is the total size of allowed and knownDebt. Lower it when
// an entry goes; never raise it: a higher number is a new special case that is
// excused instead of fixed.
const maxAddonReferences = 59

const repoRoot = "../../.."

// allowed lists the literals that are not the add-on: a model or TTS concept,
// a feature, a protocol, a tool group, a third-party service or an ordinary
// word that happens to equal an add-on ID.
var allowed = []entry{
	{"core/backend/tts.go", "voice", "the TTS voice parameter"},
	{"core/gallery/importers/vibevoice-cpp.go", "voice", "the TTS voice option of a model"},
	{"core/http/endpoints/openai/realtime_s2s.go", "voice", "the realtime voice parameter"},
	{"core/services/localaitools/inference.go", "voice", "the TTS voice argument of a client tool"},
	{"core/services/localaitools/clienttools.go", "voice", "the name of the voice recognition client tool"},
	{"core/services/localaitools/clienttools.go", "face", "the name of the face recognition client tool"},
	{"core/services/studio/wellknown/schema.go", "voice", "the voice setting of the well-known sound config"},
	{"core/services/studio/wellknown/sound.go", "voice", "the voice setting of the well-known sound config"},
	{"core/services/p2ppair/words.go", "face", "a word of the pairing word list"},
	{"core/services/p2ppair/words.go", "voice", "a word of the pairing word list"},
	{"core/http/react-ui/src/components/wellknown/SettingsTabs.jsx", "voice", "the voice tab of the sound settings"},
	{"core/http/react-ui/src/components/wellknown/SoundTab.jsx", "voice", "the voice setting of the sound settings"},
	{"core/http/react-ui/src/pages/InstalledModels.jsx", "face", "the face recognition model kind"},
	{"core/http/react-ui/src/pages/InstalledModels.jsx", "voice", "the voice recognition model kind"},
	{"core/http/react-ui/src/utils/entityGroups.js", "voice", "the voice recognition entity group"},
	{"core/http/react-ui/src/utils/identity.js", "face", "the face recognition call kind"},
	{"core/http/react-ui/src/utils/identity.js", "voice", "the voice recognition call kind"},
	{"core/config/meta/registry.go", "quantization", "the quantization field of a model config"},
	{"core/gallery/importers/transformers.go", "quantization", "the quantization option of a model import"},
	{"core/http/auth/permissions.go", "quantization", "the quantization API feature"},
	{"core/http/routes/features.go", "quantization", "the quantization API feature"},
	{"core/http/endpoints/localai/api_instructions.go", "quantization", "the quantization API capability area"},
	{"core/http/endpoints/localai/api_instructions.go", "fine-tuning", "the fine-tuning API capability area"},
	{"core/http/endpoints/localai/finetune.go", "fine-tuning", "the fine-tuning API feature"},
	{"core/http/endpoints/localai/quantization.go", "quantization", "the quantization API feature"},
	{"core/http/endpoints/localai/remote_models.go", "quantization", "the quantization API feature"},
	{"core/services/quantization/service.go", "quantization", "the quantization service of the host"},
	{"core/services/addons/hostops/engine_jobs.go", "fine-tuning", "the host job engines that add-ons call, by feature"},
	{"core/services/addons/hostops/engine_jobs.go", "quantization", "the host job engines that add-ons call, by feature"},
	{"core/http/auth/models.go", "github", "the GitHub login provider"},
	{"core/http/react-ui/src/pages/Login.jsx", "github", "the GitHub login provider"},
	{"core/http/react-ui/src/App.jsx", "github", "the GitHub icon of the footer link"},
	{"core/http/react-ui/src/utils/faIcon.js", "github", "the GitHub brand icon name"},
	{"core/services/plugins/fetch/fetch.go", "github", "a plugin source hosted on GitHub"},
	{"core/services/plugins/store/types.go", "github", "a plugin source hosted on GitHub"},
	{"core/services/addons/hostops/instance.go", "github", "the github: URI scheme of a model source"},
	{"core/http/react-ui/src/addons/sdk.js", "calendar", "an icon name of the add-on SDK"},
	{"core/http/react-ui/src/components/projects/ProjectAutomations.jsx", "calendar", "the calendar icon of a scheduled automation"},
	{"core/http/react-ui/src/pages/AgentJobs.jsx", "calendar", "the calendar icon of the next run"},
	{"core/http/react-ui/src/pages/Home.jsx", "home-assistant", "the test ID of the LocalAI assistant button"},
	{"core/http/react-ui/src/components/swarm/AddWorkerSteps.jsx", "kubernetes", "the Kubernetes tab of the worker setup"},
	{"core/http/react-ui/src/utils/addWorker.js", "kubernetes", "the Kubernetes way to add a worker"},
	{"core/http/auth/usage.go", "web", "the usage source of a web UI session"},
	{"core/http/react-ui/src/utils/traffic.js", "web", "the usage source of a web UI session"},
	{"core/http/react-ui/src/utils/chatApps.js", "web", "the web platform of a chat app"},
	{"core/services/studio/builtins/builtins.go", "web", "the id of the built-in Web tool group of chats"},

	// A held write of a handover job that only the web UI can decide: the
	// kind of a request and of its notice that waits for the web UI, kept as
	// stored. It is the word "web", not the Web add-on.
	{"core/services/studio/handoverapproval.go", "web", "the kind of a held-write request and notice that waits for the web UI, kept as stored; it is not the Web add-on"},

	{"core/services/studio/datareach/datareach.go", "web", "the id of the built-in Web tool group of chats"},
	{"core/http/react-ui/src/hooks/useToolGroups.js", "web", "the id of the built-in Web tool group of chats"},
	{"core/http/react-ui/src/utils/agentPresets.js", "web", "the id of the built-in Web tool group of chats"},
	{"core/http/react-ui/src/utils/chatReach.js", "web", "the id of the built-in Web tool group of chats"},
	{"core/http/react-ui/src/utils/toolLabels.js", "web", "the id of the built-in Web tool group of chats"},
	{"core/services/studio/skills/parse.go", "sandbox", "the sandbox key of a skill's frontmatter"},
	{"core/services/studio/addonoutcome.go", "studio", "the origin of a call made by the chats service"},
	{"core/services/studio/connectorsend.go", "studio", "the origin of a call made by the chats service"},
	{"core/services/studio/memoryprovider.go", "studio", "the origin of a call made by the chats service"},
	{"core/services/studio/triggertrace.go", "studio", "the origin of a call made by the chats service"},
}

// knownDebt lists the literals that are add-on specifics still in the code.
// Each entry says what removes it. The list may only shrink: a fixed entry
// fails until it is deleted, and maxAddonReferences falls with the list.
var knownDebt = []debt{
	{entry{"core/http/endpoints/studio/triggerhook.go", "github", "the GitHub signature scheme names the sender"}, "the webhook start moves the sender name to the trigger"},
	{entry{"core/services/studio/convert/run.go", "telegram", "the import of a bot from another tool makes a binding of this connector kind"}, "a later step of the conversion drops the add-on specific of the connector import"},
}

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
	GinkgoHelper()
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

// scanAddonReferences returns "path literal" for every finding under root.
func scanAddonReferences(root string, match func(string) bool) map[string]bool {
	GinkgoHelper()
	found := map[string]bool{}
	fset := token.NewFileSet()
	walk := func(dir string, take func(rel string) bool, scan func(path, rel string)) {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if n := d.Name(); n == "node_modules" || n == "dist" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(root, path)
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

// excuse splits the findings into the ones that no entry knows, and the use
// of each allowed and knownDebt entry. A finding matches an entry when the
// entry names the same file and the same literal, exactly.
func excuse(found map[string]bool) (unexcused []string, usedAllowed, usedDebt []bool) {
	GinkgoHelper()
	usedAllowed = make([]bool, len(allowed))
	usedDebt = make([]bool, len(knownDebt))
	covers := func(e entry, key string) bool {
		file, lit, _ := strings.Cut(key, " ")
		return e.file == file && e.lit == lit
	}
	for key := range found {
		excused := false
		for i, a := range allowed {
			if covers(a, key) {
				usedAllowed[i], excused = true, true
			}
		}
		for i, d := range knownDebt {
			if covers(d.entry, key) {
				usedDebt[i], excused = true, true
			}
		}
		if !excused {
			unexcused = append(unexcused, key)
		}
	}
	slices.Sort(unexcused)
	return
}

var _ = Describe("add-on references in the host", func() {
	It("names no add-on ID or event type in core/ or the React UI beyond the shrinking allowlist", func() {
		ids, types := addonNames()
		found := scanAddonReferences(repoRoot, referenceMatcher(ids, types))
		unexcused, usedAllowed, usedDebt := excuse(found)
		Expect(unexcused).To(BeEmpty(), "these name an add-on in the host: read it from the add-on's manifest (the automations catalog, the event declarations) instead; if the name is not the add-on, add it to allowed with the reason")
		for i, a := range allowed {
			Expect(usedAllowed[i]).To(BeTrue(), "allowed entry %s %q (%s) matches nothing; remove it", a.file, a.lit, a.why)
		}
		for i, d := range knownDebt {
			Expect(usedDebt[i]).To(BeTrue(), "knownDebt entry %s %q is fixed; delete it and lower maxAddonReferences", d.file, d.lit)
		}
		Expect(len(allowed)+len(knownDebt)).To(BeNumerically("<=", maxAddonReferences), "the exception list may only shrink: fix the hit instead of adding an entry")
		for _, d := range knownDebt {
			Expect(d.why).NotTo(BeEmpty())
			Expect(d.removedBy).NotTo(BeEmpty(), "%s %q: say what removes this entry", d.file, d.lit)
		}
		for _, a := range allowed {
			Expect(a.why).NotTo(BeEmpty())
		}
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

	It("fails on an add-on ID that no allowed or known debt entry excuses", func() {
		// A literal that names an add-on kind no entry knows must still fail:
		// the split excuses the listed literals, it does not make the check
		// go away. A scratch tree keeps the proof hermetic.
		root := GinkgoT().TempDir()
		dir := filepath.Join(root, "core", "fake")
		Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
		Expect(os.MkdirAll(filepath.Join(root, "core", "http", "react-ui", "src"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "kind.go"), []byte("package fake\n\nconst kind = \"widgetbox\"\n"), 0o644)).To(Succeed())

		found := scanAddonReferences(root, func(s string) bool { return s == "widgetbox" })
		Expect(found).To(HaveKey("core/fake/kind.go widgetbox"), "the scanner missed a literal that names an add-on")

		unexcused, _, _ := excuse(found)
		Expect(unexcused).To(Equal([]string{"core/fake/kind.go widgetbox"}), "an add-on ID that no entry knows must fail the scanner")
	})

	It("treats tests and fixtures as out of scope", func() {
		Expect(fixturePath("core/services/studio/x_test.go")).To(BeTrue())
		Expect(fixturePath("core/services/studio/store/storetest/contract.go")).To(BeTrue())
		Expect(fixturePath("core/http/react-ui/src/utils/x.test.js")).To(BeTrue())
		Expect(fixturePath("core/services/studio/triggerhook.go")).To(BeFalse())
	})
})
