// SPDX-License-Identifier: MIT
package tools_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mudler/LocalAI/addons/ssh/internal/tools"
	"github.com/mudler/LocalAI/addons/ssh/sshtest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeHost answers workspace.export from a map of workspace paths.
type fakeHost struct {
	dir   string
	files map[string][]byte
	calls int
}

func (h *fakeHost) Do(_ context.Context, _ string, op string, args, out any) error {
	h.calls++
	a := args.(map[string]string)
	data, ok := h.files[a["path"]]
	if op != "workspace.export" || !ok {
		return &contract.HostError{Code: contract.HostNotFound, Message: "no"}
	}
	to := filepath.Join(h.dir, filepath.FromSlash(a["to"]))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	return os.WriteFile(to, data, 0o600)
}

// remote runs the commands of the connection on the local shell, inside a
// folder that stands for the home of the login user. The fixed scripts of
// the add-on are plain POSIX shell, so they run for real.
type remote struct {
	home string
	// mangle changes the bytes the command reads from standard input.
	mangle func([]byte) []byte
}

func (r *remote) handle(command string, s sshtest.Streams) int {
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = r.home
	in, _ := io.ReadAll(s.Stdin)
	if r.mangle != nil {
		in = r.mangle(in)
	}
	cmd.Stdin = bytes.NewReader(in)
	cmd.Stdout, cmd.Stderr = s.Stdout, s.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		return 255
	}
	return 0
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func entries(dir string) []string {
	es, _ := os.ReadDir(dir)
	var n []string
	for _, e := range es {
		n = append(n, e.Name())
	}
	return n
}

var _ = Describe("upload and download", func() {
	var (
		f  *fixture
		r  *remote
		hh *fakeHost
	)
	BeforeEach(func() {
		r = &remote{home: GinkgoT().TempDir()}
		f = newFixture(sshtest.Options{Handler: r.handle})
		hh = &fakeHost{dir: GinkgoT().TempDir(), files: map[string][]byte{}}
		f.rt.WithDataDir(hh.dir).WithHostOps(hh)
	})
	AfterEach(func() { f.srv.Close() })

	do := func(op, tool string, args map[string]any) (contract.Receipt, reply, error) {
		p, err := f.rt.Preview(ctx, f.env(op, tool, args))
		if err != nil {
			return contract.Receipt{}, reply{}, err
		}
		rc, err := f.rt.Apply(ctx, f.env(op, tool, args), p.Revision)
		var rp reply
		if err == nil && len(rc.Result.Payload) > 0 {
			noLeak(rc.Result.Payload)
			Expect(json.Unmarshal(rc.Result.Payload, &rp)).To(Succeed())
		}
		return rc, rp, err
	}

	Describe("upload", func() {
		It("shows host, path and size in the preview, never the content", func() {
			hh.files["/in.bin"] = []byte("TOPSECRETCONTENT")
			p, err := f.rt.Preview(ctx, f.env("u0", tools.ToolUpload, map[string]any{"source": "/in.bin", "path": "out.bin"}))
			Expect(err).NotTo(HaveOccurred())
			s := sampleOf(p)
			Expect(s).To(HaveKeyWithValue("host", user+"@"+f.srv.Address()))
			Expect(s).To(HaveKeyWithValue("path", "out.bin"))
			Expect(s).To(HaveKeyWithValue("size", BeNumerically("==", 16)))
			Expect(s).To(HaveKeyWithValue("mode", "0644"))
			Expect(s).To(HaveKeyWithValue("overwrite", false))
			Expect(string(p.Summary)).NotTo(ContainSubstring("TOPSECRETCONTENT"))
			Expect(f.srv.Logins()).To(Equal(0))
			Expect(entries(filepath.Join(hh.dir, "work"))).To(BeEmpty())
			noLeak(p.Summary)
		})

		It("sends a binary file, sets the mode and returns size and sha256", func() {
			data := make([]byte, 100_000)
			for i := range data {
				data[i] = byte(i * 7)
			}
			hh.files["/in.bin"] = data
			rc, rp, err := do("u1", tools.ToolUpload, map[string]any{"source": "/in.bin", "path": "out.bin", "fileMode": "0600"})
			Expect(err).NotTo(HaveOccurred())
			Expect(rc.State).To(Equal(contract.ReceiptCommitted))
			Expect(rp.Data).To(HaveKeyWithValue("uploaded", true))
			Expect(rp.Data).To(HaveKeyWithValue("size", BeNumerically("==", len(data))))
			Expect(rp.Data).To(HaveKeyWithValue("sha256", sum(data)))
			Expect(rp.Data).To(HaveKeyWithValue("overwritten", false))
			got, err := os.ReadFile(filepath.Join(r.home, "out.bin"))
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(data))
			st, _ := os.Stat(filepath.Join(r.home, "out.bin"))
			Expect(st.Mode().Perm()).To(Equal(os.FileMode(0o600)))
			Expect(entries(r.home)).To(Equal([]string{"out.bin"}))
			Expect(entries(filepath.Join(hh.dir, "work"))).To(BeEmpty())
			Expect(f.srv.Commands()[0]).NotTo(ContainSubstring(string(data[:10])))
		})

		It("refuses to replace an existing file unless overwrite is true", func() {
			Expect(os.WriteFile(filepath.Join(r.home, "out.txt"), []byte("old"), 0o644)).To(Succeed())
			hh.files["/in.txt"] = []byte("new")
			_, rp, err := do("u2", tools.ToolUpload, map[string]any{"source": "/in.txt", "path": "out.txt"})
			Expect(err).NotTo(HaveOccurred())
			Expect(rp.Data).To(HaveKeyWithValue("uploaded", false))
			Expect(rp.Data["reason"]).To(ContainSubstring("overwrite is false"))
			b, _ := os.ReadFile(filepath.Join(r.home, "out.txt"))
			Expect(string(b)).To(Equal("old"))
			Expect(entries(r.home)).To(Equal([]string{"out.txt"}))

			_, rp, err = do("u3", tools.ToolUpload, map[string]any{"source": "/in.txt", "path": "out.txt", "overwrite": true})
			Expect(err).NotTo(HaveOccurred())
			Expect(rp.Data).To(HaveKeyWithValue("uploaded", true))
			Expect(rp.Data).To(HaveKeyWithValue("overwritten", true))
			b, _ = os.ReadFile(filepath.Join(r.home, "out.txt"))
			Expect(string(b)).To(Equal("new"))
			Expect(entries(r.home)).To(Equal([]string{"out.txt"}))
		})

		It("leaves no partial file when the transfer is cut short", func() {
			r.mangle = func(b []byte) []byte { return b[:len(b)/2] }
			hh.files["/in.txt"] = []byte(strings.Repeat("0123456789", 1000))
			_, rp, err := do("u4", tools.ToolUpload, map[string]any{"source": "/in.txt", "path": "out.txt"})
			Expect(err).NotTo(HaveOccurred())
			Expect(rp.Data).To(HaveKeyWithValue("uploaded", false))
			Expect(rp.Data["reason"]).To(ContainSubstring("nothing was kept"))
			Expect(entries(r.home)).To(BeEmpty())
		})

		It("refuses a missing destination directory and a directory as destination", func() {
			hh.files["/in.txt"] = []byte("x")
			_, rp, _ := do("u5", tools.ToolUpload, map[string]any{"source": "/in.txt", "path": "nodir/out.txt"})
			Expect(rp.Data["reason"]).To(ContainSubstring("does not exist"))
			Expect(os.Mkdir(filepath.Join(r.home, "d"), 0o755)).To(Succeed())
			_, rp, _ = do("u6", tools.ToolUpload, map[string]any{"source": "/in.txt", "path": "d", "overwrite": true})
			Expect(rp.Data["reason"]).To(ContainSubstring("is a directory"))
			Expect(entries(filepath.Join(r.home, "d"))).To(BeEmpty())
		})

		It("refuses a source over the size cap and sends nothing", func() {
			hh.files["/big"] = make([]byte, tools.MaxFileBytes+1)
			_, _, err := do("u7", tools.ToolUpload, map[string]any{"source": "/big", "path": "big"})
			Expect(err).To(MatchError(ContainSubstring("larger than 16 MiB")))
			Expect(f.srv.Logins()).To(Equal(0))
			Expect(entries(filepath.Join(hh.dir, "work"))).To(BeEmpty())
		})

		It("accepts a file of exactly the cap", func() {
			hh.files["/max"] = make([]byte, tools.MaxFileBytes)
			_, rp, err := do("u8", tools.ToolUpload, map[string]any{"source": "/max", "path": "max"})
			Expect(err).NotTo(HaveOccurred())
			Expect(rp.Data).To(HaveKeyWithValue("uploaded", true))
		})

		DescribeTable("refuses a path or an argument that is not safe",
			func(args map[string]any, msg string) {
				hh.files["/in.txt"] = []byte("x")
				a := map[string]any{"source": "/in.txt", "path": "ok.txt"}
				for k, v := range args {
					a[k] = v
				}
				_, err := f.rt.Preview(ctx, f.env("bad", tools.ToolUpload, a))
				Expect(err).To(MatchError(ContainSubstring(msg)))
				Expect(f.srv.Logins()).To(Equal(0))
				Expect(f.srv.Commands()).To(BeEmpty())
			},
			Entry("empty path", map[string]any{"path": " "}, "path is empty"),
			Entry("parent segment", map[string]any{"path": "a/../b"}, ".. segment"),
			Entry("leading parent", map[string]any{"path": "../b"}, ".. segment"),
			Entry("directory", map[string]any{"path": "a/"}, "not a directory"),
			Entry("tilde", map[string]any{"path": "~/x"}, "must not start with ~"),
			Entry("newline", map[string]any{"path": "a\nb"}, "control character"),
			Entry("nul", map[string]any{"path": "a\x00b"}, "control character"),
			Entry("escape", map[string]any{"path": "a\x1b[2Jb"}, "control character"),
			Entry("too long", map[string]any{"path": strings.Repeat("a", tools.MaxRemotePath+1)}, "longer than"),
			Entry("the credential in the path", map[string]any{"path": "x/" + pass}, "credential"),
			Entry("a bad mode", map[string]any{"fileMode": "4755"}, "three octal digits"),
			Entry("a non octal mode", map[string]any{"fileMode": "0o7"}, "three octal digits"),
			Entry("an empty source", map[string]any{"source": ""}, "source is empty"),
			Entry("a source with a control character", map[string]any{"source": "/a\nb"}, "source holds a control character"),
			Entry("an unknown argument", map[string]any{"content": "x"}, "arguments do not match"),
		)

		It("keeps a path that starts with a dash from being read as an option", func() {
			hh.files["/in.txt"] = []byte("x")
			_, rp, err := do("u9", tools.ToolUpload, map[string]any{"source": "/in.txt", "path": "-rf"})
			Expect(err).NotTo(HaveOccurred())
			Expect(rp.Data).To(HaveKeyWithValue("uploaded", true))
			Expect(entries(r.home)).To(Equal([]string{"-rf"}))
		})

		It("quotes a path with spaces and quotes", func() {
			hh.files["/in.txt"] = []byte("x")
			name := "it's $(id) `x`; a b.txt"
			_, rp, err := do("u10", tools.ToolUpload, map[string]any{"source": "/in.txt", "path": name})
			Expect(err).NotTo(HaveOccurred())
			Expect(rp.Data).To(HaveKeyWithValue("uploaded", true))
			Expect(entries(r.home)).To(Equal([]string{name}))
		})

		It("refuses a source that is not found, and a host without file access", func() {
			_, _, err := do("u11", tools.ToolUpload, map[string]any{"source": "/nope", "path": "x"})
			Expect(err).To(MatchError(ContainSubstring("source file was not found")))
			f.rt.WithHostOps(nil)
			_, _, err = do("u12", tools.ToolUpload, map[string]any{"source": "/nope", "path": "x"})
			Expect(err).To(MatchError(ContainSubstring("no access to the files")))
		})

		It("rejects the apply when the file changed after the preview", func() {
			hh.files["/in.txt"] = []byte("one")
			args := map[string]any{"source": "/in.txt", "path": "out.txt"}
			p, err := f.rt.Preview(ctx, f.env("u13", tools.ToolUpload, args))
			Expect(err).NotTo(HaveOccurred())
			hh.files["/in.txt"] = []byte("two")
			rc, err := f.rt.Apply(ctx, f.env("u13", tools.ToolUpload, args), p.Revision)
			Expect(err).NotTo(HaveOccurred())
			Expect(rc.State).To(Equal(contract.ReceiptRejected))
			Expect(entries(r.home)).To(BeEmpty())
			Expect(f.srv.Commands()).To(BeEmpty())
		})

		It("sends a command that holds no file content and answers a repeat from the journal", func() {
			hh.files["/in.txt"] = []byte("PAYLOAD-MARKER")
			args := map[string]any{"source": "/in.txt", "path": "out.txt"}
			p, _ := f.rt.Preview(ctx, f.env("u14", tools.ToolUpload, args))
			_, err := f.rt.Apply(ctx, f.env("u14", tools.ToolUpload, args), p.Revision)
			Expect(err).NotTo(HaveOccurred())
			_, err = f.rt.Apply(ctx, f.env("u14", tools.ToolUpload, args), p.Revision)
			Expect(err).NotTo(HaveOccurred())
			Expect(f.srv.Commands()).To(HaveLen(1))
			Expect(f.srv.Commands()[0]).NotTo(ContainSubstring("PAYLOAD-MARKER"))
			Expect(f.srv.Commands()[0]).NotTo(ContainSubstring(pass))
		})
	})

	Describe("download", func() {
		open := func(rc contract.Receipt, i int) []byte {
			env := f.env("x", tools.ToolDownload, nil)
			env.Request.OperationID = "d"
			env.Authority.Scope = "output"
			rd, err := f.rt.OpenOutput(ctx, env, rc.Result.Outputs[i].Handle)
			Expect(err).NotTo(HaveOccurred())
			defer rd.Close()
			b, _ := io.ReadAll(rd)
			return b
		}
		get := func(op, p string) (contract.Receipt, reply, error) {
			// The output is bound to the operation id the host serves it for.
			return func() (contract.Receipt, reply, error) {
				args := map[string]any{"path": p}
				pv, err := f.rt.Preview(ctx, f.env(op, tools.ToolDownload, args))
				if err != nil {
					return contract.Receipt{}, reply{}, err
				}
				rc, err := f.rt.Apply(ctx, f.env(op, tools.ToolDownload, args), pv.Revision)
				var rp reply
				if err == nil {
					noLeak(rc.Result.Payload)
					Expect(json.Unmarshal(rc.Result.Payload, &rp)).To(Succeed())
				}
				return rc, rp, err
			}()
		}

		It("publishes a binary file unchanged with name, size and sha256", func() {
			data := make([]byte, 70_000)
			for i := range data {
				data[i] = byte(i)
			}
			data = append(data, 0xff, 0xfe, 0x00, 0xc3)
			Expect(os.WriteFile(filepath.Join(r.home, "My file (1).bin"), data, 0o600)).To(Succeed())
			rc, rp, err := get("d", "My file (1).bin")
			Expect(err).NotTo(HaveOccurred())
			Expect(rp.Data).To(HaveKeyWithValue("downloaded", true))
			Expect(rp.Data).To(HaveKeyWithValue("size", BeNumerically("==", len(data))))
			Expect(rp.Data).To(HaveKeyWithValue("sha256", sum(data)))
			Expect(rp.Data).To(HaveKeyWithValue("name", "My_file__1_.bin"))
			Expect(rc.Result.Outputs).To(HaveLen(1))
			o := rc.Result.Outputs[0]
			Expect(o.Name).To(Equal("My_file__1_.bin"))
			Expect(contract.ValidChatOutputName(o.Name)).To(BeTrue())
			Expect(o.MediaType).To(Equal("application/octet-stream"))
			Expect(o.Preview).To(BeEmpty())
			Expect(open(rc, 0)).To(Equal(data))
		})

		It("downloads a file and uploads the published copy with the same sha256", func() {
			data := make([]byte, 50_000)
			for i := range data {
				data[i] = byte(i*13 + 5)
			}
			Expect(os.WriteFile(filepath.Join(r.home, "src.bin"), data, 0o640)).To(Succeed())
			rc, rp, err := get("d", "src.bin")
			Expect(err).NotTo(HaveOccurred())
			// The host serves the published copy at its chat path.
			published := "/workspace/output/0123456789abcdef0123456789abcdef/" + rc.Result.Outputs[0].Name
			hh.files[published] = open(rc, 0)
			_, up, err := do("rt2", tools.ToolUpload, map[string]any{"source": published, "path": "copy.bin"})
			Expect(err).NotTo(HaveOccurred())
			Expect(up.Data).To(HaveKeyWithValue("uploaded", true))
			Expect(up.Data).To(HaveKeyWithValue("sha256", rp.Data["sha256"]))
			got, _ := os.ReadFile(filepath.Join(r.home, "copy.bin"))
			Expect(got).To(Equal(data))
		})

		It("shows host, path and size in the preview and reads nothing", func() {
			Expect(os.WriteFile(filepath.Join(r.home, "a.txt"), []byte("hello"), 0o644)).To(Succeed())
			p, err := f.rt.Preview(ctx, f.env("d1", tools.ToolDownload, map[string]any{"path": "a.txt"}))
			Expect(err).NotTo(HaveOccurred())
			s := sampleOf(p)
			Expect(s).To(HaveKeyWithValue("path", "a.txt"))
			Expect(s).To(HaveKeyWithValue("size", BeNumerically("==", 5)))
			Expect(s).To(HaveKeyWithValue("host", user+"@"+f.srv.Address()))
			Expect(string(p.Summary)).NotTo(ContainSubstring("hello"))
		})

		It("gives a text preview for a text file", func() {
			Expect(os.WriteFile(filepath.Join(r.home, "a.txt"), []byte("hello"), 0o644)).To(Succeed())
			rc, _, err := get("d2", "a.txt")
			Expect(err).NotTo(HaveOccurred())
			Expect(rc.Result.Outputs[0].Preview).To(Equal("hello"))
		})

		It("refuses a directory, a missing file and a special file", func() {
			Expect(os.Mkdir(filepath.Join(r.home, "dir"), 0o755)).To(Succeed())
			Expect(syscall.Mkfifo(filepath.Join(r.home, "pipe"), 0o600)).To(Succeed())
			_, _, err := get("d3", "dir")
			Expect(err).To(MatchError(ContainSubstring("is a directory")))
			_, _, err = get("d4", "missing")
			Expect(err).To(MatchError(ContainSubstring("does not exist")))
			_, _, err = get("d5", "pipe")
			Expect(err).To(MatchError(ContainSubstring("not a regular file")))
		})

		It("fails above the size cap and does not truncate", func() {
			p := filepath.Join(r.home, "big")
			Expect(os.WriteFile(p, nil, 0o644)).To(Succeed())
			Expect(os.Truncate(p, tools.MaxFileBytes+1)).To(Succeed())
			_, _, err := get("d6", "big")
			Expect(err).To(MatchError(ContainSubstring("larger than")))
			// A call that skips the preview still gets no bytes and no file.
			args := map[string]any{"path": "big"}
			pv, _ := f.rt.Preview(ctx, f.env("d7", tools.ToolDownload, map[string]any{"path": "a"}))
			_ = pv
			rc, err := f.rt.Apply(ctx, f.env("d7", tools.ToolDownload, args), contract.Revision{Schema: 1, Data: 0})
			Expect(err).NotTo(HaveOccurred())
			Expect(rc.Result.Outputs).To(BeEmpty())
		})

		It("accepts a file of exactly the cap", func() {
			Expect(os.WriteFile(filepath.Join(r.home, "max"), make([]byte, tools.MaxFileBytes), 0o644)).To(Succeed())
			rc, rp, err := get("d8", "max")
			Expect(err).NotTo(HaveOccurred())
			Expect(rp.Data).To(HaveKeyWithValue("downloaded", true))
			Expect(rc.Result.Outputs[0].Size).To(BeEquivalentTo(tools.MaxFileBytes))
		})

		It("does not publish a file that holds the credential", func() {
			Expect(os.WriteFile(filepath.Join(r.home, "leak"), []byte("x "+pass+" y"), 0o644)).To(Succeed())
			rc, rp, err := get("d9", "leak")
			Expect(err).NotTo(HaveOccurred())
			Expect(rp.Data).To(HaveKeyWithValue("downloaded", false))
			Expect(rp.Data["reason"]).To(ContainSubstring("holds the credential"))
			Expect(rc.Result.Outputs).To(BeEmpty())
		})

		It("does not publish when the file does not fit the store", func() {
			f.rt.WithOutputLimits(tools.MaxFileBytes, 10)
			Expect(os.WriteFile(filepath.Join(r.home, "a"), []byte(strings.Repeat("z", 100)), 0o644)).To(Succeed())
			rc, rp, err := get("d10", "a")
			Expect(err).NotTo(HaveOccurred())
			Expect(rp.Data).To(HaveKeyWithValue("downloaded", false))
			Expect(rc.Result.Outputs).To(BeEmpty())
		})

		DescribeTable("refuses a path that is not safe",
			func(p string) {
				_, err := f.rt.Preview(ctx, f.env("bad", tools.ToolDownload, map[string]any{"path": p}))
				Expect(err).To(HaveOccurred())
				Expect(f.srv.Logins()).To(Equal(0))
			},
			Entry("empty", ""), Entry("parent", "../etc/passwd"), Entry("inner parent", "a/../../b"),
			Entry("tilde", "~/.ssh/id"), Entry("newline", "a\nb"), Entry("nul", "a\x00"), Entry("directory", "a/"),
		)
	})
})
