package mcpconns_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

const fileSecret = "hidden-value-42"

func blob(uri, data string) mcp.Content {
	return &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: uri, MIMEType: "application/octet-stream", Blob: []byte(data)}}
}

// fileTool is the only tool of a server that answers with content, resolved as
// a connector whose plugin settings hold fileSecret.
func fileTool(content ...mcp.Content) mcpconns.Tool { return limitedFileTool(nil, content...) }

// limitedFileTool is fileTool on a service with the given limits.
func limitedFileTool(limits func() mcpconns.FileLimits, content ...mcp.Content) mcpconns.Tool {
	srv := mcp.NewServer(&mcp.Implementation{Name: "files", Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "get-files"}, func(context.Context, *mcp.CallToolRequest, echoIn) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: content}, nil, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(h)
	DeferCleanup(func() { ts.CloseClientConnections(); ts.Close() })
	// A large result takes longer than the short call timeout of the other specs.
	e := newEnv(func(o *mcpconns.Options) {
		o.CallTimeout = mcpconns.DefaultCallTimeout
		o.FileLimits = limits
	})
	ctx := specCtx()
	Expect(e.svc.SyncPlugin(ctx, "u1", "in-1", "p", "sha256:a", []mcpconns.PluginServer{{
		Name: "files", URL: ts.URL, Headers: map[string]string{"X-Key": fileSecret}, Redact: []string{fileSecret},
	}})).To(Succeed())
	tools, missing := e.svc.Resolve(ctx, "u1", nil, true)
	Expect(missing).To(BeEmpty())
	Expect(tools).To(HaveLen(1))
	return tools[0]
}

func runFiles(tool mcpconns.Tool) (string, []mcpconns.File) {
	out, files, err := tool.RunFiles(specCtx(), json.RawMessage(`{"text":"x"}`))
	Expect(err).NotTo(HaveOccurred())
	return out, files
}

func names(files []mcpconns.File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Name
	}
	return out
}

var _ = Describe("files of a connector tool", func() {
	It("keeps a blob resource as a file named after the URI", func() {
		tool := fileTool(&mcp.TextContent{Text: "here it is"}, blob("agent-run://r1/out/a.log", "hello world"))
		out, files := runFiles(tool)
		Expect(out).To(Equal("here it is"))
		Expect(files).To(Equal([]mcpconns.File{{Name: "a.log", MIMEType: "application/octet-stream", Data: []byte("hello world")}}))

		same, err := tool.Run(specCtx(), json.RawMessage(`{"text":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(same).To(Equal(out))
	})

	It("keeps the bytes of a text resource", func() {
		_, files := runFiles(fileTool(&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///tmp/my%20notes.md?v=2", MIMEType: "text/markdown", Text: "# Report"}}))
		Expect(files).To(Equal([]mcpconns.File{{Name: "my notes.md", MIMEType: "text/markdown", Data: []byte("# Report")}}))
	})

	It("names the files and holds no base64 when the result is resources only", func() {
		tool := fileTool(blob("agent-run://r1/a.log", "hello world"), blob("agent-run://r1/b.log", "bye"))
		out, files := runFiles(tool)
		Expect(files).To(HaveLen(2))
		Expect(out).To(Equal("The tool returned files: a.log, b.log"))
		Expect(out).NotTo(ContainSubstring(base64.StdEncoding.EncodeToString([]byte("hello world"))))

		same, err := tool.Run(specCtx(), json.RawMessage(`{"text":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(same).To(Equal(out))
	})

	It("keeps the other content of a result without a text", func() {
		out, files := runFiles(fileTool(&mcp.ResourceLink{URI: "https://files.example/x", Name: "x"}, blob("r://a.log", "hello world")))
		Expect(files).To(HaveLen(1))
		Expect(out).To(ContainSubstring("https://files.example/x"))
		Expect(out).NotTo(ContainSubstring(base64.StdEncoding.EncodeToString([]byte("hello world"))))
	})

	It("keeps at most ten files and names the others", func() {
		var content []mcp.Content
		for i := range mcpconns.MaxResultFiles + 1 {
			content = append(content, blob(fmt.Sprintf("r://run/f%02d.log", i), "x"))
		}
		out, files := runFiles(fileTool(content...))
		Expect(files).To(HaveLen(10))
		Expect(out).To(ContainSubstring("f10.log"))
		Expect(out).To(ContainSubstring("more than 10 files"))
	})

	// 64 MiB of blobs is one message of about 86 MiB on the wire, so this also
	// shows that the client transport carries it.
	It("keeps at most 64 MiB of bytes in one result", func() {
		half := strings.Repeat("a", mcpconns.MaxResultFileBytes/2)
		out, files := runFiles(fileTool(blob("r://a.bin", half), blob("r://b.bin", half), blob("r://c.bin", "x"), blob("r://empty.bin", "")))
		Expect(names(files)).To(Equal([]string{"a.bin", "b.bin", "empty.bin"}))
		Expect(out).To(ContainSubstring("c.bin"))
		Expect(out).To(ContainSubstring("64 MiB"))
	})

	It("reads the limits at each call and takes the default for zero or less", func() {
		limits := mcpconns.FileLimits{Files: 1, Bytes: 100}
		var content []mcp.Content
		for i := range mcpconns.MaxResultFiles + 1 {
			content = append(content, blob(fmt.Sprintf("r://run/f%02d.log", i), "abc"))
		}
		tool := limitedFileTool(func() mcpconns.FileLimits { return limits }, content...)
		out, files := runFiles(tool)
		Expect(files).To(HaveLen(1))
		Expect(out).To(ContainSubstring("more than 1 files"))

		limits = mcpconns.FileLimits{Files: 20, Bytes: 7}
		out, files = runFiles(tool)
		Expect(files).To(HaveLen(2))
		Expect(out).To(ContainSubstring("over 7 bytes"))

		limits = mcpconns.FileLimits{Files: -1, Bytes: -1}
		_, files = runFiles(tool)
		Expect(files).To(HaveLen(mcpconns.MaxResultFiles))
		limits = mcpconns.FileLimits{}
		_, files = runFiles(tool)
		Expect(files).To(HaveLen(mcpconns.MaxResultFiles))
	})

	It("names a resource after the host of a URI without a path", func() {
		_, files := runFiles(fileTool(blob("r://a.log", "a"), blob("urn:report", "b")))
		Expect(names(files)).To(Equal([]string{"a.log", "report"}))
	})

	It("gives files with the same name different names", func() {
		_, files := runFiles(fileTool(blob("r://1/name.ext", "a"), blob("r://2/name.ext", "b"), blob("r://3/name-2.ext", "c"), blob("r://4/name.ext", "d")))
		Expect(names(files)).To(Equal([]string{"name.ext", "name-2.ext", "name-2-2.ext", "name-3.ext"}))
	})

	It("keeps a long repeated name within the name limit", func() {
		long := strings.Repeat("é", 100) + ".log"
		_, files := runFiles(fileTool(blob("r://1/"+long, "a"), blob("r://2/"+long, "b")))
		Expect(files).To(HaveLen(2))
		for _, f := range files {
			Expect(contract.SafeFileName(f.Name)).To(Equal(f.Name))
		}
		Expect(files[1].Name).To(HaveSuffix("-2.log"))
	})

	It("makes unsafe and empty names safe", func() {
		_, files := runFiles(fileTool(blob("../../x", "a"), blob("", "b"), blob(`r://run/..%2F..%5Cy`, "c"), blob("r://run/", "d")))
		Expect(names(files)).To(Equal([]string{"x", "file", "y", "file-2"}))
	})

	It("gives the model the text of the text resources when the result has no text", func() {
		text := func(uri, body string) mcp.Content {
			return &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: uri, MIMEType: "text/plain", Text: body}}
		}
		tool := fileTool(text("r://run/a.md", "# Report"), blob("r://run/b.bin", "binary bytes"), text("r://run/c.env", "KEY="+fileSecret))
		out, files := runFiles(tool)
		Expect(names(files)).To(Equal([]string{"a.md", "b.bin"}))
		Expect(out).To(Equal("The tool returned files: a.md, b.bin\n" +
			"The file c.env was not kept: it holds a secret of the connector.\n" +
			"# Report\nKEY=***"))
		Expect(out).NotTo(ContainSubstring(base64.StdEncoding.EncodeToString([]byte("binary bytes"))))

		same, err := tool.Run(specCtx(), json.RawMessage(`{"text":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(same).To(Equal(out), "a wait compares the outputs of two calls")
		app, err := tool.RunApp(specCtx(), json.RawMessage(`{"text":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(app.Text).To(HavePrefix(out + "\n"), "then the line of an app tool about its files")
	})

	It("cuts a long text of a resource and keeps the whole file", func() {
		body := strings.Repeat("a", 300<<10)
		out, files := runFiles(fileTool(&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "r://run/a.txt", Text: body}}))
		Expect(files).To(HaveLen(1))
		Expect(files[0].Data).To(HaveLen(len(body)))
		Expect(len(out)).To(BeNumerically("<", 257<<10))
		Expect(out).To(HaveSuffix("[cut: the content is longer than 256 KiB]"))
	})

	It("leaves the text of a resource out when the result has a text", func() {
		out, files := runFiles(fileTool(
			&mcp.TextContent{Text: "done"},
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "r://run/a.md", Text: "# Report"}},
		))
		Expect(files).To(HaveLen(1))
		Expect(out).To(Equal("done"))
	})

	It("takes names that differ only in Unicode form as the same name", func() {
		_, files := runFiles(fileTool(blob("r://1/\u00e9.log", "a"), blob("r://2/e\u0301.log", "b"), blob("r://3/E\u0301.log", "c")))
		Expect(names(files)).To(Equal([]string{"\u00e9.log", "e\u0301-2.log", "E\u0301-3.log"}))
	})

	It("masks a secret that is percent-encoded in a URI or a MIME type", func() {
		encoded := strings.ReplaceAll(fileSecret, "-", "%2D")
		typed := &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "r://run/typed", MIMEType: "text/plain; k=" + encoded, Text: "x"}}
		out, files := runFiles(fileTool(
			blob("r://run/"+encoded+".txt", "a"),
			blob("urn:"+encoded+".bin", "b"),
			blob("r://run/"+encoded+"%zz.log", "c"), // not a URI
			typed,
		))
		Expect(names(files)).To(Equal([]string{"___.txt", "___.bin", "___%zz.log", "typed"}))
		Expect(files[3].MIMEType).To(Equal("text/plain; k=***"))
		Expect(out).NotTo(ContainSubstring(fileSecret))
		Expect(out).NotTo(ContainSubstring(encoded))
	})

	It("names only a few of the files that are not kept", func() {
		var content []mcp.Content
		for i := range 500 {
			content = append(content, blob(fmt.Sprintf("r://run/f%03d.log", i), "x"))
		}
		out, files := runFiles(fileTool(content...))
		Expect(files).To(HaveLen(mcpconns.MaxResultFiles))
		Expect(out).To(ContainSubstring("f010.log"))
		Expect(out).To(ContainSubstring("f014.log"))
		Expect(out).NotTo(ContainSubstring("f015.log"))
		Expect(out).To(HaveSuffix("\nAnd 485 more files were not kept."))
	})

	It("takes names that differ only in case as the same name", func() {
		_, files := runFiles(fileTool(blob("r://1/A.log", "a"), blob("r://2/a.log", "b"), blob("r://3/a-2.LOG", "c")))
		Expect(names(files)).To(Equal([]string{"A.log", "a-2.log", "a-2-2.LOG"}))
	})

	It("drops a resource that holds a hidden secret and names it", func() {
		out, files := runFiles(fileTool(
			&mcp.TextContent{Text: "done"},
			blob("r://run/leak.env", "KEY="+fileSecret),
			blob("r://run/"+fileSecret+".txt", "clean"),
		))
		Expect(out).To(HavePrefix("done\n"))
		Expect(out).To(ContainSubstring("leak.env"))
		Expect(out).To(ContainSubstring("secret"))
		Expect(out).NotTo(ContainSubstring(fileSecret))
		Expect(names(files)).To(Equal([]string{"___.txt"}))
	})
})

var _ = Describe("files of a connector tool for an app", func() {
	It("says that the files were not saved", func() {
		res, err := fileTool(blob("run://1/a.log", "one")).RunApp(specCtx(), json.RawMessage(`{"text":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Text).To(Equal("The tool returned files: a.log\nThe files were not saved: a tool with an app view does not save files."))
	})

	It("adds nothing for a result without files", func() {
		res, err := fileTool(&mcp.TextContent{Text: "done"}).RunApp(specCtx(), json.RawMessage(`{"text":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Text).To(Equal("done"))
	})
})
