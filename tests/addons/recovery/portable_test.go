//go:build !windows

// SPDX-License-Identifier: MIT
package recovery_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("portable Tables recovery", func() {
	It("moves a database between owners through a forwarding frontend and preserves a later edit on retry", func() {
		src := ready(false)
		id := src.database("bob", "create-portable", "Sales")
		apply := func(h *host, user, op, tool string, args map[string]any) {
			GinkgoHelper()
			b, _ := json.Marshal(map[string]any{"operationId": op, "generation": 1, "revision": h.revision(user, id), "tool": tool, "arguments": args})
			res := h.send("POST", "/api/addons/resources/"+id+"/apply", string(b), h.tab(user, id))
			Expect(res.code).To(Equal(200), res.raw)
		}
		query := func(h *host, user string) string {
			GinkgoHelper()
			b, _ := json.Marshal(map[string]any{"operationId": "query-portable", "generation": 1, "addonId": "tables", "resourceId": id, "action": "read", "arguments": map[string]string{"tool": "rows-query", "table": "Orders"}})
			res := h.send("POST", "/api/addons/dispatch", string(b), h.bearer(user))
			Expect(res.code).To(Equal(200), res.raw)
			return res.raw
		}
		history := func(h *host) string {
			GinkgoHelper()
			driver := "sqlite"
			if slices.Contains(sql.Drivers(), "sqlite3") {
				driver = "sqlite3"
			}
			db, e := sql.Open(driver, "file:"+h.dbFile(id)+"?mode=ro")
			Expect(e).NotTo(HaveOccurred())
			defer func() { _ = db.Close() }()
			var snapshot string
			Expect(db.QueryRow("SELECT group_concat(detail) FROM (SELECT sql AS detail FROM sqlite_schema WHERE type='table' UNION ALL SELECT operation_id||inverse FROM tables_changes ORDER BY detail)").Scan(&snapshot)).To(Succeed())
			return snapshot
		}
		apply(src, "bob", "create-table", "tables-create", map[string]any{"table": "Orders"})
		apply(src, "bob", "add-column", "columns-add", map[string]any{"table": "Orders", "column": "Item", "type": "text"})
		apply(src, "bob", "add-row", "rows-insert", map[string]any{"table": "Orders", "rows": []map[string]string{{"Item": "paper"}}})
		before := history(src)
		Expect(before).To(ContainSubstring("delete-row"))
		Expect(query(src, "bob")).To(ContainSubstring("paper"))
		root := filepath.Join(src.owner.Root, "data", "tables")
		Expect(os.WriteFile(filepath.Join(root, "attachment"), []byte(strings.Repeat("x", 3<<20)), 0600)).To(Succeed())
		const base = "/api/addons/recovery/portable/"
		const password = "long test passphrase"
		payload := map[string]any{"ids": []string{"tables"}, "passphrase": password, "operationId": "export"}
		raw, _ := json.Marshal(payload)
		front := src.frontend()
		Expect(serve(front, "POST", base+"export", string(raw), src.tab("bob", "export")).code).To(Equal(403))
		Expect(serve(front, "POST", base+"export", string(raw), src.tab("alice", "other")).code).To(Equal(403))
		got := serve(front, "POST", base+"export", string(raw), src.tab("alice", "export"))
		Expect(got.code).To(Equal(200), got.raw)
		src.running()
		dst := ready(false)
		in := map[string]any{"archive": got.body["archive"], "passphrase": password, "users": map[string]string{"bob": "carol"}, "operationId": "preview"}
		b, _ := json.Marshal(in)
		view := serve(dst.frontend(), "POST", base+"preview", string(b), dst.tab("alice", "preview"))
		Expect(view.code).To(Equal(200), view.raw)
		Expect(view.body["blockers"]).To(BeNil())
		in["restore_id"] = view.body["restore_id"]
		in["replace"] = true
		applied := dst.admin(base+"restore", "apply", in)
		Expect(applied.code).To(Equal(200), applied.raw)
		dst.running()
		name, e := dst.name("carol", id)
		Expect(e).NotTo(HaveOccurred())
		Expect(name).To(Equal("Sales"))
		_, e = dst.name("bob", id)
		Expect(e).To(HaveOccurred())
		Expect(history(dst)).To(Equal(before))
		Expect(query(dst, "carol")).To(ContainSubstring("paper"))
		apply(dst, "carol", "record-edit", "rows-insert", map[string]any{"table": "Orders", "rows": []map[string]string{{"Item": "ink"}}})
		change := dst.rename("carol", id, "edit", "Invoices", dst.revision("carol", id))
		Expect(change.code).To(Equal(200), change.raw)
		dst.stop()
		dst.start()
		dst.running()
		again := dst.admin(base+"restore", "retry", in)
		Expect(again.code).To(Equal(200), again.raw)
		name, e = dst.name("carol", id)
		Expect(e).NotTo(HaveOccurred())
		Expect(name).To(Equal("Invoices"))
		Expect(query(dst, "carol")).To(ContainSubstring("ink"))
	})
})
