// SPDX-License-Identifier: MIT
package script_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/scriptrt/internal/script"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

const addonJSON = `{"id":"demo","version":"0.1.0","title":"Demo","description":"Demo."}`

// pkgDir writes a package with the given main.js (and extra files) and returns its folder.
func pkgDir(main string, extra ...string) string {
	dir := GinkgoT().TempDir()
	Expect(os.MkdirAll(filepath.Join(dir, "script"), 0o755)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(dir, "addon.json"), []byte(addonJSON), 0o644)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(dir, "script", "main.js"), []byte(main), 0o644)).To(Succeed())
	for i := 0; i+1 < len(extra); i += 2 {
		p := filepath.Join(dir, extra[i])
		Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
		Expect(os.WriteFile(p, []byte(extra[i+1]), 0o644)).To(Succeed())
	}
	return dir
}

func env(tool string, args map[string]any) contract.Envelope {
	a := map[string]any{"tool": tool}
	for k, v := range args {
		a[k] = v
	}
	raw, _ := json.Marshal(a)
	return contract.Envelope{
		Request:   contract.Request{AddonID: "demo", OperationID: "op-1", Generation: 1, Action: "read", Arguments: raw},
		Authority: contract.Authority{Actor: contract.Actor{UserID: "ann", CredentialID: "c1", Mode: "named-user"}, Scope: "read", ExpiresAt: time.Now().Add(time.Hour)},
	}
}

func newRuntime(main string, l script.Limits) (*script.Runtime, string) {
	pkg, err := script.Load(pkgDir(main))
	Expect(err).NotTo(HaveOccurred())
	data := GinkgoT().TempDir()
	return script.NewRuntime(pkg, data, l), data
}

func read(rt *script.Runtime, tool string, args map[string]any) map[string]any {
	res, err := rt.Read(context.Background(), env(tool, args))
	Expect(err).NotTo(HaveOccurred())
	var out map[string]any
	Expect(json.Unmarshal(res.Payload, &out)).To(Succeed())
	return out
}

func tool(body string) string {
	return `addon.tool({name:"t", description:"A test tool.", input:{type:"object",properties:{n:{type:"integer",maximum:10},s:{type:"string",maxLength:5}}}, handler:function(args, ctx){` + body + `}});`
}

var _ = Describe("loading a package", func() {
	It("derives a manifest that the host accepts", func() {
		pkg, err := script.Load("../../examples/hello")
		Expect(err).NotTo(HaveOccurred())
		raw, err := pkg.Manifest()
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(raw)
		Expect(err).NotTo(HaveOccurred())
		Expect(m.ID).To(Equal("hello-js"))
		Expect(m.Executable).To(Equal("scriptrt"))
		Expect(m.Capabilities.Tools).To(ConsistOf("greet"))
		Expect(string(raw)).To(ContainSubstring(`"additionalProperties": false`))
	})

	DescribeTable("refuses a broken package",
		func(main, msg string) {
			_, err := script.Load(pkgDir(main))
			Expect(err).To(MatchError(ContainSubstring(msg)))
		},
		Entry("syntax error", `addon.tool({`, "main.js"),
		Entry("no tool", `var x = 1;`, "registers no tool"),
		Entry("exception at load", `throw new Error("boom")`, "boom"),
		Entry("write tool", `addon.tool({name:"t",description:"d",kind:"write",handler:function(){}})`, "only read tools"),
		Entry("bad name", `addon.tool({name:"Bad Name",description:"d",handler:function(){}})`, "name must be"),
		Entry("no handler", `addon.tool({name:"t",description:"d"})`, "handler must be a function"),
		Entry("twice", tool("")+tool(""), "registered twice"),
		Entry("non-object schema", `addon.tool({name:"t",description:"d",input:{type:"string"},handler:function(){}})`, `type "object"`),
		Entry("loop at load", `while(true){}`, "ran out of time"),
	)

	It("refuses a bad addon.json", func() {
		dir := pkgDir(tool("return 1"))
		Expect(os.WriteFile(filepath.Join(dir, "addon.json"), []byte(`{"id":"X","version":"1"}`), 0o644)).To(Succeed())
		_, err := script.Load(dir)
		Expect(err).To(MatchError(ContainSubstring("id must be")))
		Expect(os.WriteFile(filepath.Join(dir, "addon.json"), []byte(`{"id":"demo","version":"1","network":["x"]}`), 0o644)).To(Succeed())
		_, err = script.Load(dir)
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("a tool call", func() {
	var rt *script.Runtime
	var limits script.Limits
	BeforeEach(func() {
		limits = script.DefaultLimits()
		limits.Timeout = 300 * time.Millisecond
	})

	It("returns the JSON the handler returns and passes the actor", func() {
		rt, _ = newRuntime(tool(`return {got: args.n, who: ctx.actor.id, mode: ctx.actor.mode}`), limits)
		Expect(read(rt, "t", map[string]any{"n": 3})).To(Equal(map[string]any{"got": 3.0, "who": "ann", "mode": "named-user"}))
	})

	It("settles a promise that is already resolved", func() {
		rt, _ = newRuntime(tool(`return Promise.resolve({ok:true})`), limits)
		Expect(read(rt, "t", nil)).To(HaveKeyWithValue("ok", true))
	})

	It("reports a promise that never settles", func() {
		rt, _ = newRuntime(tool(`return new Promise(function(){})`), limits)
		Expect(read(rt, "t", nil)["error"]).To(ContainSubstring("did not settle"))
	})

	It("reports an exception of the script as an answer the author can read", func() {
		rt, _ = newRuntime(tool(`log.info("before"); throw new Error("nope")`), limits)
		out := read(rt, "t", nil)
		Expect(out["ok"]).To(BeFalse())
		Expect(out["error"]).To(ContainSubstring("nope"))
		Expect(out["logs"]).To(ConsistOf("info: before"))
	})

	It("answers an unknown tool as not found", func() {
		rt, _ = newRuntime(tool(`return 1`), limits)
		_, err := rt.Read(context.Background(), env("other", nil))
		Expect(err).To(MatchError(protocol.ErrNotFound))
	})

	It("does not run a write or an action", func() {
		rt, _ = newRuntime(tool(`return 1`), limits)
		_, err := rt.Preview(context.Background(), env("t", nil))
		Expect(err).To(HaveOccurred())
		_, err = rt.Apply(context.Background(), env("t", nil), contract.Revision{})
		Expect(err).To(HaveOccurred())
	})

	DescribeTable("checks the arguments against the schema",
		func(args map[string]any, msg string) {
			rt, _ = newRuntime(tool(`return {ok:true}`), limits)
			Expect(read(rt, "t", args)["error"]).To(ContainSubstring(msg))
		},
		Entry("unknown", map[string]any{"x": 1}, "unknown argument"),
		Entry("type", map[string]any{"n": "a"}, "must be integer"),
		Entry("fraction", map[string]any{"n": 1.5}, "must be integer"),
		Entry("range", map[string]any{"n": 11}, "above the maximum"),
		Entry("length", map[string]any{"s": "abcdef"}, "too long"),
	)

	Describe("limits", func() {
		It("stops an endless loop", func() {
			rt, _ = newRuntime(tool(`while(true){}`), limits)
			start := time.Now()
			out := read(rt, "t", nil)
			Expect(out["error"]).To(ContainSubstring("ran out of time"))
			Expect(time.Since(start)).To(BeNumerically("<", 3*time.Second))
		})

		It("stops a loop that allocates", func() {
			rt, _ = newRuntime(tool(`var a=[]; for(;;){a.push({});a.length>2000000&&(a=[])}`), limits)
			Expect(read(rt, "t", nil)["error"]).To(ContainSubstring("ran out of time"))
		})

		It("stops a regular expression that backtracks for ever", func() {
			rt, _ = newRuntime(tool(`return {m: /(a+)+$/.test("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa!")}`), limits)
			start := time.Now()
			out := read(rt, "t", nil)
			Expect(out["ok"]).To(BeFalse())
			Expect(time.Since(start)).To(BeNumerically("<", 10*time.Second))
		})

		It("stops deep recursion", func() {
			rt, _ = newRuntime(tool(`function f(){return f()+1} return f()`), limits)
			Expect(read(rt, "t", nil)["ok"]).To(BeFalse())
		})

		It("refuses an answer that is too large", func() {
			limits.PayloadBytes = 100
			rt, _ = newRuntime(tool(`return {s: "x".repeat(1000)}`), limits)
			Expect(read(rt, "t", nil)["error"]).To(ContainSubstring("too large"))
		})

		It("keeps the time limit per call", func() {
			rt, _ = newRuntime(tool(`if (args.n === 1) { while(true){} } return {ok:true}`), limits)
			Expect(read(rt, "t", map[string]any{"n": 1})["ok"]).To(BeFalse())
			Expect(read(rt, "t", map[string]any{"n": 2})["ok"]).To(BeTrue())
		})

		It("stops when the request is cancelled", func() {
			rt, _ = newRuntime(tool(`while(true){}`), script.DefaultLimits())
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			start := time.Now()
			res, err := rt.Read(ctx, env("t", nil))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(res.Payload)).To(ContainSubstring("script error"))
			Expect(time.Since(start)).To(BeNumerically("<", 2*time.Second))
		})
	})

	Describe("the sandbox", func() {
		It("has no file, process, module or network binding", func() {
			rt, _ = newRuntime(tool(`
				var names = ["process","require","module","fs","fetch","XMLHttpRequest","WebSocket","Deno","Bun","child_process","os","net","http","host","Buffer","setTimeout","setInterval","WebAssembly","importScripts"];
				var found = names.filter(function(n){ return typeof globalThis[n] !== "undefined" });
				return {found: found};`), limits)
			Expect(read(rt, "t", nil)["found"]).To(BeEmpty())
		})

		It("does not expose the Go side of a value", func() {
			rt, _ = newRuntime(tool(`return {t: typeof ctx.actor.constructor, e: typeof storage.__proto__.exec}`), limits)
			out := read(rt, "t", nil)
			Expect(out["e"]).To(Equal("undefined"))
		})

		It("can not import a module", func() {
			_, err := script.Load(pkgDir(`import x from "fs"; ` + tool("")))
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("storage", func() {
		It("keeps a value between calls and between runtimes on the same data folder", func() {
			var data string
			rt, data = newRuntime(tool(`var n=(storage.get("n")||0)+1; storage.set("n",n); storage.set("o",{a:[1,2]}); return {n:n, keys:storage.list()}`), limits)
			Expect(read(rt, "t", nil)["n"]).To(BeEquivalentTo(1))
			Expect(read(rt, "t", nil)["n"]).To(BeEquivalentTo(2))
			pkg, err := script.Load(pkgDir(tool(`return {n: storage.get("n"), o: storage.get("o"), missing: storage.get("zzz"), keys: storage.list("o")}`)))
			Expect(err).NotTo(HaveOccurred())
			out := read(script.NewRuntime(pkg, data, limits), "t", nil)
			Expect(out).To(HaveKeyWithValue("n", BeEquivalentTo(2)))
			Expect(out["missing"]).To(BeNil())
			Expect(out["keys"]).To(ConsistOf("o"))
		})

		It("deletes a key", func() {
			rt, _ = newRuntime(tool(`storage.set("k",1); storage.delete("k"); storage.delete("k"); return {v: storage.get("k")}`), limits)
			Expect(read(rt, "t", nil)["v"]).To(BeNil())
		})

		DescribeTable("refuses a key that leaves the folder",
			func(key string) {
				rt, data := newRuntime(tool(`storage.set(args.s, 1); return {}`), limits)
				_ = data
				out := read(rt, "t", map[string]any{"s": key})
				Expect(out["error"]).To(Or(ContainSubstring("invalid storage key"), ContainSubstring("too long")))
			},
			Entry("parent", "../x"),
			Entry("slash", "a/b"),
			Entry("dot", ".."),
			Entry("hidden", ".x"),
			Entry("empty", ""),
		)

		It("bounds a value", func() {
			rt, data := newRuntime(tool(`storage.set("big", "x".repeat(2*1024*1024)); return {}`), limits)
			Expect(read(rt, "t", nil)["error"]).To(ContainSubstring("larger than"))
			ents, _ := os.ReadDir(filepath.Join(data, "storage"))
			Expect(ents).To(BeEmpty())
		})
	})
})

var _ = Describe("the check", func() {
	It("runs the tests of the package", func() {
		dir := pkgDir(tool(`return {double: (args.n||0)*2}`),
			"tests/a.test.js", `assert(callTool("t",{n:4}).double === 8, "double")`)
		pkg, err := script.Load(dir)
		Expect(err).NotTo(HaveOccurred())
		report, err := pkg.Check(script.DefaultLimits())
		Expect(err).NotTo(HaveOccurred())
		Expect(report).To(ContainSubstring("ok   a.test.js"))
	})

	It("fails with the message of a failed assertion", func() {
		dir := pkgDir(tool(`return {}`), "tests/b.test.js", `assert(false, "expected more")`)
		pkg, err := script.Load(dir)
		Expect(err).NotTo(HaveOccurred())
		report, err := pkg.Check(script.DefaultLimits())
		Expect(err).To(HaveOccurred())
		Expect(report).To(And(ContainSubstring("FAIL b.test.js"), ContainSubstring("expected more")))
	})

	It("checks the hello example", func() {
		pkg, err := script.Load("../../examples/hello")
		Expect(err).NotTo(HaveOccurred())
		report, err := pkg.Check(script.DefaultLimits())
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.TrimSpace(report)).To(ContainSubstring("tools: greet"))
	})
})
