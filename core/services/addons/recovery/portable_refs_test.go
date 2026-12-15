// SPDX-License-Identifier: MIT
package recovery_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("portable reference selectors", func() {
	It("updates a frozen row and its nested undo record only on the staged copy and preserves its trigger", func() {
		src := newRig(policy.ModeNamedUser, "a", "b")
		dst := newRig(policy.ModeNamedUser, "a", "b")
		refs := []contract.DataReference{{File: "*/frozen.db", Table: "docs", Column: "owner", Kind: "user"}, {File: "*/frozen.db", Table: "docs", Column: "history", Kind: "user", Path: "undo.*.old.user"}}
		for _, r := range []*rig{src, dst} {
			r.host.info.Receipt.Manifest.Data = &contract.DataSettings{Portable: &contract.PortableData{References: refs}}
		}
		Expect(os.MkdirAll(filepath.Join(src.host.data, "one"), 0700)).To(Succeed())
		db, e := sql.Open(recovery.SQLiteDriver, filepath.Join(src.host.data, "one", "frozen.db"))
		Expect(e).NotTo(HaveOccurred())
		for _, stmt := range []string{"CREATE TABLE docs(owner TEXT,history BLOB)", `INSERT INTO docs VALUES ('a', CAST('{"undo":[{"old":{"user":"a"}}]}' AS BLOB))`, `INSERT INTO docs VALUES ('b',CAST('{"undo":[{"old":{"user":"b"}}]}' AS BLOB))`,
			`INSERT INTO docs VALUES ('a','{"undo":[{"old":{"user":"a"}}]}')`,
			`INSERT INTO docs VALUES ('b','{"undo":[{"old":{"user":"b"}}]}')`,
			`CREATE TRIGGER freeze BEFORE UPDATE ON docs BEGIN SELECT RAISE(ABORT,'frozen'); END`} {
			_, e = db.Exec(stmt)
			Expect(e).NotTo(HaveOccurred())
		}
		Expect(db.Close()).To(Succeed())
		q := recovery.PortableRequest{IDs: []string{addon}, Passphrase: "a long test passphrase"}
		ctx := context.Background()
		out, e := src.rec.Portable(ctx, src.admin(), "export", q)
		Expect(e).NotTo(HaveOccurred())
		q.Archive = out.Archive
		q.Users = map[string]string{"a": "b", "b": "a"}
		preview, e := dst.rec.Portable(ctx, dst.admin(), "preview", q)
		Expect(e).NotTo(HaveOccurred())
		Expect(preview.Blockers).To(BeEmpty())
		q.RestoreID = preview.RestoreID
		_, e = dst.rec.Portable(ctx, dst.admin(), "restore", q)
		Expect(e).NotTo(HaveOccurred())
		for r, want := range map[*rig]string{src: "a", dst: "b"} {
			db, e = sql.Open(recovery.SQLiteDriver, filepath.Join(r.host.data, "one", "frozen.db"))
			Expect(e).NotTo(HaveOccurred())
			other := "b"
			if want == "b" {
				other = "a"
			}
			for i, user := range []string{want, other, want, other} {
				var owner, history, kind string
				Expect(db.QueryRow("SELECT owner,history,typeof(history) FROM docs WHERE rowid=?", i+1).Scan(&owner, &history, &kind)).To(Succeed())
				Expect(owner).To(Equal(user))
				Expect(history).To(MatchJSON(`{"undo":[{"old":{"user":"` + user + `"}}]}`))
				if i < 2 {
					Expect(kind).To(Equal("blob"))
				} else {
					Expect(kind).To(Equal("text"))
				}
			}
			_, e = db.Exec("UPDATE docs SET owner='x'")
			Expect(e).To(HaveOccurred())
			Expect(db.Close()).To(Succeed())
		}
	})
})
