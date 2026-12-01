// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	chatstore "github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/jsonstore"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The files a tool published to a chat open through workspace.export for the
// same chat only. The fixture uses the JSON stores, which need no database.
var _ = Describe("workspace.export of a published chat file", func() {
	var (
		ctx  = context.Background()
		fs   *files.Service
		host *WorkspaceHost
		data string
		save func(user, chat, name string, b []byte) string
	)
	BeforeEach(func() {
		tmp := GinkgoT().TempDir()
		bs, err := blob.NewFS(filepath.Join(tmp, "blobs"))
		Expect(err).NotTo(HaveOccurred())
		ws, err := jsonstore.New("", bs, jsonstore.Options{Admin: files.AdminPrincipal})
		Expect(err).NotTo(HaveOccurred())
		fs = files.New(ws)
		chats, err := chatstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		fs.SetOutputStore(chats)
		for u, cs := range map[string][]string{"alice": {"chatA", "chatB"}, "bob": {"bobChat"}} {
			Expect(fs.EnsureHome(ctx, u)).To(Succeed())
			for _, c := range cs {
				Expect(chats.CreateChat(ctx, session.ChatRecord{Principal: u, ID: c})).To(Succeed())
			}
		}
		data = filepath.Join(tmp, "data")
		Expect(os.MkdirAll(filepath.Join(data, "addon"), 0o700)).To(Succeed())
		save = func(user, chat, name string, b []byte) string {
			p, err := fs.SaveOutput(ctx, workspace.Actor{Principal: user, ChatID: chat}, name, int64(len(b)), strings.NewReader(string(b)))
			Expect(err).NotTo(HaveOccurred())
			return p
		}
		host = &WorkspaceHost{
			Store:     ws,
			Principal: func(a contract.Actor) string { return a.UserID },
			DataDir:   func(id string) string { return filepath.Join(data, id) },
			Access: func(ctx context.Context, p, chat string) (session.Access, error) {
				if chat == "" {
					return session.Access{}, session.ErrNotFound
				}
				a := workspace.Actor{Principal: p, ChatID: chat}
				v, err := session.BuildView(ctx, ws, a, session.HomePath(p), "", nil, slog.New(slog.DiscardHandler))
				if err != nil {
					return session.Access{}, err
				}
				return session.NewAccess(a, v)
			},
			Outputs: func(ctx context.Context, a workspace.Actor, guest string) (io.ReadCloser, int64, bool, error) {
				if !strings.HasPrefix(guest, files.OutputPrefix) {
					return nil, 0, false, nil
				}
				rd, n, err := fs.OpenOutput(ctx, a, guest)
				if err != nil {
					return nil, 0, true, err
				}
				return rd, n.Size, true, nil
			},
		}
	})

	export := func(user, chat, path, to string) error {
		args, _ := json.Marshal(map[string]string{"path": path, "to": to})
		_, err := host.export(ctx, Call{AddonID: "addon", Scope: "read", ChatID: chat, ChatPrincipal: user, Actor: contract.Actor{UserID: user}, Arguments: args})
		return err
	}

	It("copies the file of the chat that owns it, bytes unchanged", func() {
		b := []byte{0, 1, 2, 0xff, 0xfe, 'a', '\n', 0xc3}
		p := save("alice", "chatA", "report.bin", b)
		Expect(strings.HasPrefix(p, "/workspace/output/")).To(BeTrue())
		Expect(export("alice", "chatA", p, "work/in.bin")).To(Succeed())
		got, err := os.ReadFile(filepath.Join(data, "addon", "work", "in.bin"))
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(b))
	})

	It("refuses the file of another chat of the same user", func() {
		p := save("alice", "chatA", "report.txt", []byte("mine"))
		Expect(export("alice", "chatB", p, "in.txt")).To(HaveOccurred())
		_, err := os.Stat(filepath.Join(data, "addon", "in.txt"))
		Expect(err).To(HaveOccurred())
	})

	It("refuses the file of another user", func() {
		p := save("bob", "bobChat", "secret.txt", []byte("bob's"))
		Expect(export("alice", "chatA", p, "in.txt")).To(HaveOccurred())
		_, err := os.Stat(filepath.Join(data, "addon", "in.txt"))
		Expect(err).To(HaveOccurred())
	})

	It("refuses a call that no chat made", func() {
		p := save("alice", "chatA", "report.txt", []byte("mine"))
		Expect(export("alice", "", p, "in.txt")).To(HaveOccurred())
		// The opener of the host also refuses an actor without a chat.
		_, _, ok, err := host.Outputs(ctx, workspace.Actor{Principal: "alice"}, p)
		Expect(ok).To(BeTrue())
		Expect(err).To(HaveOccurred())
	})

	It("refuses an escape from the output folder", func() {
		p := save("alice", "chatA", "report.txt", []byte("mine"))
		id := strings.Split(strings.TrimPrefix(p, files.OutputPrefix), "/")[0]
		for _, bad := range []string{
			files.OutputPrefix + "../../etc/passwd",
			files.OutputPrefix + id + "/../" + id + "/report.txt/x",
			files.OutputPrefix + id + "/../../x",
			files.OutputPrefix + id + "//report.txt",
			files.OutputPrefix + id + "/report.txt/extra",
			files.OutputPrefix + id,
			files.OutputPrefix,
			files.OutputPrefix + id + "/.hidden",
			files.OutputPrefix + id + "/rep\x00ort.txt",
		} {
			Expect(export("alice", "chatA", bad, "in.txt")).To(HaveOccurred(), "%q", bad)
		}
	})

	It("keeps the protections of the destination", func() {
		p := save("alice", "chatA", "report.txt", []byte("mine"))
		for _, to := range []string{"../x.txt", "/tmp/x.txt", "out/../../x.txt", "out/", ""} {
			Expect(export("alice", "chatA", p, to)).To(HaveOccurred(), "to %q", to)
		}
		secret := filepath.Join(GinkgoT().TempDir(), "secret.txt")
		Expect(os.WriteFile(secret, []byte("host secret"), 0o600)).To(Succeed())
		Expect(os.Symlink(secret, filepath.Join(data, "addon", "link.txt"))).To(Succeed())
		Expect(export("alice", "chatA", p, "link.txt")).To(HaveOccurred())
		b, _ := os.ReadFile(secret)
		Expect(string(b)).To(Equal("host secret"))
	})

	It("leaves the output path unreachable when the host sets no opener", func() {
		p := save("alice", "chatA", "report.txt", []byte("mine"))
		host.Outputs = nil
		Expect(export("alice", "chatA", p, "in.txt")).To(HaveOccurred())
	})
})
