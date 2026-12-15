// SPDX-License-Identifier: MIT

//go:build cgo

package recovery_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Backup of add-on data on a build with cgo", func() {
	It("backs up a database that uses features of a recent SQLite", func() {
		r := newRig(policy.ModeNamedUser, "admin")
		dir := filepath.Join(r.root, "data", addon)
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		db, e := sql.Open(recovery.SQLiteDriver, fileDSN(filepath.Join(dir, "notes.db")))
		Expect(e).NotTo(HaveOccurred())
		defer func() { _ = db.Close() }()
		for _, q := range []string{
			`CREATE TABLE notes(body TEXT, j BLOB CHECK(json_valid(j, 8)), n INTEGER GENERATED ALWAYS AS (octet_length(body)) STORED)`,
			`CREATE INDEX notes_concat ON notes(concat(body, '!'))`,
			`CREATE INDEX notes_json ON notes(j->>'a')`,
			`INSERT INTO notes(body, j) VALUES('hello', jsonb('{"a":1}'))`,
		} {
			_, e = db.Exec(q)
			Expect(e).NotTo(HaveOccurred(), q)
		}
		rc, e := r.rec.Backup(context.Background(), addon)
		Expect(e).NotTo(HaveOccurred())
		Expect(rc.Verified).To(BeTrue())
	})
})
