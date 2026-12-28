package backend_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/mudler/LocalAI/pkg/grpc"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The client of a backend hides what the backend prints when the context of a
// call is zero-retention. A call with the context of the server, or with a new
// one, lost the level of its request, and the output would be kept.
var _ = Describe("The context of the calls to a backend", func() {
	allowed := map[string]string{
		"application/notifications.go Forward":     "forwards a notification, not a call to a backend",
		"cli/soundgeneration.go SoundGeneration":   "a command of the terminal, which has no request",
		"services/finetune/service.go ExportModel": "a job that an administrator starts, which has no incognito mode",
	}
	// A realtime session refuses a zero-retention request.
	refused := func(file string) bool { return strings.HasPrefix(file, "http/endpoints/openai/realtime") }

	It("keeps the privacy level of the request", func() {
		methods := map[string]bool{}
		for i, t := 0, reflect.TypeFor[grpc.Backend](); i < t.NumMethod(); i++ {
			m := t.Method(i)
			if m.Type.NumIn() > 0 && m.Type.In(0).String() == "context.Context" {
				methods[m.Name] = true
			}
		}
		for _, control := range []string{"HealthCheck", "Free", "LoadModel", "Status", "GetTokenMetrics", "ModelMetadata"} {
			delete(methods, control)
		}
		Expect(methods).To(HaveKey("TokenizeString"))
		Expect(methods).To(HaveKey("AudioTranscriptionLive"))

		detached := func(e ast.Expr) bool {
			switch v := e.(type) {
			case *ast.CallExpr: // context.Background()
				sel, ok := v.Fun.(*ast.SelectorExpr)
				return ok && (sel.Sel.Name == "Background" || sel.Sel.Name == "TODO")
			case *ast.SelectorExpr: // appConfig.Context
				return v.Sel.Name == "Context"
			}
			return false
		}
		seen, found := 0, []string{}
		root := ".."
		Expect(filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "react-ui" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) < 1 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || !methods[sel.Sel.Name] {
					return true
				}
				seen++
				if name := rel + " " + sel.Sel.Name; detached(call.Args[0]) && !refused(rel) && allowed[name] == "" {
					found = append(found, name)
				}
				return true
			})
			return nil
		})).To(Succeed())
		Expect(seen).To(BeNumerically(">", 30), "the scan finds the calls")
		Expect(found).To(BeEmpty(), "wrap the context: privacy.WithLevel(appConfig.Context, privacy.FromContext(ctx))")
	})
})
