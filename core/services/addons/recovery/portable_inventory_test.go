// SPDX-License-Identifier: MIT
package recovery_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type installedSet map[string]*fakeHost

func (s installedSet) Info(ctx context.Context, id string) (recovery.Info, error) {
	if s[id] == nil {
		return recovery.Info{}, nil
	}
	return s[id].Info(ctx, id)
}

func (s installedSet) Quiesce(ctx context.Context, id string) (recovery.Quiesced, error) {
	return s[id].Quiesce(ctx, id)
}

var _ = Describe("portable package inventory", func() {
	It("moves all supported data directories together, remaps their SQLite owners and excludes declared work directories", func() {
		ctx := context.Background()
		src := newRig(policy.ModeNamedUser, "a")
		dst := newRig(policy.ModeNamedUser, "b")
		manifests, e := filepath.Glob("../../../../addons/*/manifest.json")
		Expect(e).NotTo(HaveOccurred())
		Expect(manifests).NotTo(BeEmpty())
		hosts := installedSet{}
		q := recovery.PortableRequest{Passphrase: "a long test passphrase"}
		var blocked []string
		// Real add-ons load their own SQLite driver in another process.
		tool := filepath.Join(GinkgoT().TempDir(), "stores")
		if runtime.GOOS == "windows" {
			tool += ".exe"
		}
		run := func(command *exec.Cmd) {
			command.Env = append(os.Environ(), "CGO_ENABLED=0")
			log, err := command.CombinedOutput()
			Expect(err).NotTo(HaveOccurred(), "%s", log)
		}
		run(exec.Command("go", "build", "-p", "2", "-o", tool, "../../../../addons/internal/testdata/portable"))
		run(exec.Command(tool, "write", filepath.Join(src.root, "data")))
		const threadFile = "threads-1234567890abcdef.json"
		threads := fmt.Sprintf(`{"threads":[{"channel":"channel","thread":"thread","at":%d}]}`, time.Now().Unix())
		for _, file := range manifests {
			raw, e := os.ReadFile(file)
			Expect(e).NotTo(HaveOccurred())
			var m contract.Manifest
			Expect(json.Unmarshal(raw, &m)).To(Succeed())
			receipt := receipt(m.Version, m.DataFormat.Max)
			receipt.Manifest = m
			hosts[m.ID] = &fakeHost{info: recovery.Info{Receipt: receipt, Installed: true, Running: true, Enabled: true}}
			if m.Data != nil && m.Data.Portable != nil && m.Data.Portable.Unsupported != "" {
				blocked = append(blocked, m.ID)
				continue
			}
			q.IDs = append(q.IDs, m.ID)
			root := filepath.Join(src.root, "data", m.ID)
			put := func(name, contents string) {
				p := filepath.Join(root, name)
				Expect(os.MkdirAll(filepath.Dir(p), 0700)).To(Succeed())
				Expect(os.WriteFile(p, []byte(contents), 0600)).To(Succeed())
			}
			if m.ID == "discord" || m.ID == "slack" {
				put(threadFile, threads)
			}
			for _, c := range m.Data.CachePaths() {
				put(filepath.Join(c, "skip"), "skip")
			}
		}
		src.rec = src.rec.With(hosts)
		dst.rec = dst.rec.With(hosts)
		Expect(blocked).To(ContainElement("sandbox"))
		_, e = src.rec.Portable(ctx, src.admin(), "export", recovery.PortableRequest{IDs: blocked, Passphrase: q.Passphrase})
		Expect(e).To(HaveOccurred())
		out, e := src.rec.Portable(ctx, src.admin(), "export", q)
		Expect(e).NotTo(HaveOccurred())
		q.Archive = out.Archive
		q.Users = map[string]string{"a": "b"}
		preview, e := dst.rec.Portable(ctx, dst.admin(), "preview", q)
		Expect(e).NotTo(HaveOccurred())
		Expect(preview.Blockers).To(BeEmpty())
		Expect(preview.Users).To(Equal([]string{"a"}))
		q.RestoreID = preview.RestoreID
		_, e = dst.rec.Portable(ctx, dst.admin(), "restore", q)
		Expect(e).NotTo(HaveOccurred())
		dst.newRecovery()
		dst.rec = dst.rec.With(hosts)
		Expect(dst.rec.Reconcile(ctx)).To(Succeed())
		run(exec.Command(tool, "read", filepath.Join(dst.root, "data")))
		for _, id := range q.IDs {
			root := filepath.Join(dst.root, "data", id)
			if id == "discord" || id == "slack" {
				b, e := os.ReadFile(filepath.Join(root, threadFile))
				Expect(e).NotTo(HaveOccurred())
				Expect(b).To(MatchJSON(threads))
			}
			for _, c := range hosts[id].info.Receipt.Manifest.Data.CachePaths() {
				Expect(filepath.Join(root, c, "skip")).NotTo(BeAnExistingFile())
			}
		}
	})
})
