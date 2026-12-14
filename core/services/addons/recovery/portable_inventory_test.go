// SPDX-License-Identifier: MIT
package recovery_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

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
		var dbs []string
		files := map[string]string{}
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
			put := func(name string) {
				p := filepath.Join(root, name)
				Expect(os.MkdirAll(filepath.Dir(p), 0700)).To(Succeed())
				Expect(os.WriteFile(p, []byte(m.ID), 0600)).To(Succeed())
			}
			name := "journal.json"
			switch m.ID {
			case "discord", "slack":
				name = "threads-1234567890abcdef.json"
			case "home-assistant", "kubernetes":
				name = "policy.json"
			case "web", "pikvm":
				name = "settings.json"
			}
			put(name)
			files[m.ID] = name
			for _, c := range m.Data.CachePaths() {
				put(filepath.Join(c, "skip"))
			}
			if m.Data != nil && m.Data.Portable != nil {
				for _, ref := range m.Data.Portable.References {
					if ref.Kind != "user" || ref.Table == "" {
						continue
					}
					p := filepath.Join(m.ID, ref.File)
					dbs = append(dbs, p+"|"+ref.Table)
					target := filepath.Join(src.root, "data", p)
					Expect(os.MkdirAll(filepath.Dir(target), 0700)).To(Succeed())
					db, e := sql.Open(recovery.SQLiteDriver, target)
					Expect(e).NotTo(HaveOccurred())
					_, e = db.Exec("CREATE TABLE " + ref.Table + "(owner TEXT PRIMARY KEY)")
					Expect(e).NotTo(HaveOccurred())
					_, e = db.Exec("INSERT INTO " + ref.Table + " VALUES ('a')")
					Expect(e).NotTo(HaveOccurred())
					Expect(db.Close()).To(Succeed())
				}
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
		for id, name := range files {
			root := filepath.Join(dst.root, "data", id)
			b, e := os.ReadFile(filepath.Join(root, name))
			Expect(e).NotTo(HaveOccurred())
			Expect(string(b)).To(Equal(id))
			for _, c := range hosts[id].info.Receipt.Manifest.Data.CachePaths() {
				Expect(filepath.Join(root, c, "skip")).NotTo(BeAnExistingFile())
			}
		}
		for _, part := range dbs {
			p, table, _ := strings.Cut(part, "|")
			db, e := sql.Open(recovery.SQLiteDriver, filepath.Join(dst.root, "data", p))
			Expect(e).NotTo(HaveOccurred())
			var owner string
			Expect(db.QueryRow("SELECT owner FROM " + table).Scan(&owner)).To(Succeed())
			Expect(owner).To(Equal("b"))
			Expect(db.Close()).To(Succeed())
		}
	})
})
