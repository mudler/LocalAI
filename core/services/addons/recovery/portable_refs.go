// SPDX-License-Identifier: MIT
package recovery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/portable"
)

// Only destination declarations decide which fields can change. IDs inside
// documents, queries and attachments remain bytes, never search/replace text.
type referencePlan struct {
	rec       *Recovery
	ctx       context.Context
	request   PortableRequest
	out       *PortableResult
	id        string
	resources map[string]struct {
		Owner  string
		Grants map[string]string
	}
	hashes map[string]string
}

func (p *referencePlan) user(old string) string {
	p.out.Users = append(p.out.Users, old)
	to := p.request.Users[old]
	if to == "" || p.rec.checkUser(p.ctx, p.id, to) != nil {
		p.out.Blockers = append(p.out.Blockers, "Map an active account with access to "+p.id)
		return old
	}
	return to
}

func (r *Recovery) checkUser(ctx context.Context, id, user string) error {
	if r.cfg.Policy.Mode() == "local-owner" {
		if user == "local-owner" {
			return nil
		}
		return ErrMappingInvalid
	}
	if r.cfg.Account == nil || r.cfg.Account(ctx, user) != nil {
		return ErrMappingInvalid
	}
	if r.cfg.Access != nil {
		return r.cfg.Access(ctx, user, id)
	}
	return nil
}

func (p *referencePlan) resolve(ref contract.DataReference, owner, old string) (string, error) {
	if old == "" || old == ref.Sentinel {
		return old, nil
	}
	switch ref.Kind {
	case "user":
		to := p.user(old)
		if ref.Hashed {
			p.hashes[portableHash([]byte(old))[:32]] = portableHash([]byte(to))[:32]
		}
		return to, nil
	case "agent":
		p.out.Agents = append(p.out.Agents, old)
		to := p.request.Agents[old]
		if to != "" && owner != "" && p.rec.cfg.Agent != nil && p.rec.cfg.Agent(p.ctx, owner, to) == nil {
			return to, nil
		}
	case "resource":
		if _, ok := p.resources[old]; ok {
			return old, nil
		}
	}
	if ref.Optional {
		p.out.Omissions = append(p.out.Omissions, p.id+": optional "+ref.Kind+" omitted")
		return "", nil
	}
	p.out.Blockers = append(p.out.Blockers, p.id+": unresolved "+ref.Kind)
	return old, nil
}

func (p *referencePlan) policy(raw json.RawMessage) error {
	var snap struct {
		AddonID   string
		Mode      string
		Resources json.RawMessage
	}
	if json.Unmarshal(raw, &snap) != nil || snap.AddonID != p.id || json.Unmarshal(snap.Resources, &p.resources) != nil || p.resources == nil {
		return ErrBackupCorrupt
	}
	for id, res := range p.resources {
		if !contract.ValidName(id) || res.Owner == "" {
			return ErrBackupCorrupt
		}
		p.user(res.Owner)
		for u := range res.Grants {
			p.user(u)
		}
	}
	return nil
}

func (p *referencePlan) rewriteJSON(f *portableFile, refs []contract.DataReference) error {
	owner := ""
	// Resolve the owner's identity before checking access to an agent.
	for _, user := range []bool{true, false} {
		for _, ref := range refs {
			match, _ := path.Match(ref.File, f.Path)
			if !match || ref.Table != "" || ref.Path == "" || (ref.Kind == "user") != user {
				continue
			}
			var e error
			visit := func(old string) (string, error) {
				to, err := p.resolve(ref, owner, old)
				if user && (ref.Hashed || owner == "") {
					owner = to
				}
				return to, err
			}
			if ref.Kind == "drop" {
				visit = nil
				p.out.Omissions = append(p.out.Omissions, p.id+": clear "+ref.Path)
			}
			f.Content, e = portable.RewriteReferences(f.Content, ref.Path, visit)
			if e != nil {
				return ErrBackupCorrupt
			}
		}
	}
	return nil
}

// Update references on a private staging connection. Preserve trigger rows
// verbatim without executing trigger bodies or parsing DDL from the archive.
// This keeps audit/undo triggers from recording migration as user activity.
// A failed reset, integrity check or commit discards the entire staged copy.
func (p *referencePlan) rewriteSQL(file string, refs []contract.DataReference) error {
	db, e := sql.Open(sqliteDriver, sqliteDSN(file, "rw"))
	if e != nil {
		return e
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	tx, e := db.BeginTx(p.ctx, nil)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	exec := func(stmts ...string) error {
		for _, stmt := range stmts {
			if _, e := tx.ExecContext(p.ctx, stmt); e != nil {
				return e
			}
		}
		return nil
	}
	if e = exec("PRAGMA trusted_schema=OFF", "PRAGMA temp_store=MEMORY",
		"CREATE TEMP TABLE saved_triggers AS SELECT rowid AS id,* FROM main.sqlite_schema WHERE type='trigger'",
		"PRAGMA writable_schema=ON", "DELETE FROM main.sqlite_schema WHERE type='trigger'", "PRAGMA writable_schema=RESET"); e != nil {
		return e
	}
	for _, ref := range refs {
		if e = p.rewriteColumn(tx, ref); e != nil {
			return e
		}
	}
	if e = exec("PRAGMA writable_schema=ON", "INSERT INTO main.sqlite_schema(rowid,type,name,tbl_name,rootpage,sql) SELECT * FROM temp.saved_triggers", "PRAGMA writable_schema=RESET"); e != nil {
		return e
	}
	return tx.Commit()
}

func (p *referencePlan) rewriteColumn(tx *sql.Tx, ref contract.DataReference) error {
	// Table and column are validated simple identifiers. Qualifying the
	// column prevents SQLite from treating a missing name as a literal.
	table, column := `main."`+ref.Table+`"`, `"`+ref.Column+`"`
	rows, e := tx.QueryContext(p.ctx, "SELECT DISTINCT t."+column+" FROM "+table+" AS t WHERE t."+column+" IS NOT NULL")
	if e != nil {
		return e
	}
	defer func() { _ = rows.Close() }()
	type move struct {
		old, to string
		blob    bool
	}
	var moves []move
	for rows.Next() {
		var value any
		if e = rows.Scan(&value); e != nil {
			return e
		}
		old, ok := value.(string)
		if !ok {
			b, isBlob := value.([]byte)
			if !isBlob {
				return ErrBackupCorrupt
			}
			old = string(b)
		}
		if old == "" {
			continue
		}
		resolve := func(id string) (string, error) { return p.resolve(ref, "", id) }
		var to string
		if ref.Path != "" {
			raw, err := portable.RewriteReferences([]byte(old), ref.Path, resolve)
			if err != nil {
				return err
			}
			to = string(raw)
		} else {
			to, e = resolve(old)
			if e != nil {
				return e
			}
		}
		if old != to {
			moves = append(moves, move{old, to, !ok})
		}
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if e = rows.Close(); e != nil {
		return e
	}
	if len(moves) == 0 {
		return nil
	}
	if ref.Path != "" {
		// Resolve the original value of every JSON cell exactly once. Separate
		// UPDATEs per value would remap A twice in a cycle A -> B -> A.
		if _, e = tx.ExecContext(p.ctx, "CREATE TEMP TABLE mapped_values(source PRIMARY KEY,target) WITHOUT ROWID"); e != nil {
			return e
		}
		for _, m := range moves {
			var from, to any = m.old, m.to
			if m.blob {
				from, to = []byte(m.old), []byte(m.to)
			}
			if _, e = tx.ExecContext(p.ctx, "INSERT INTO temp.mapped_values VALUES (?,?)", from, to); e != nil {
				return e
			}
		}
		if _, e = tx.ExecContext(p.ctx, "UPDATE "+table+" AS t SET "+column+"=(SELECT target FROM temp.mapped_values WHERE source=t."+column+") WHERE t."+column+" IN (SELECT source FROM temp.mapped_values)"); e != nil {
			return e
		}
		_, e = tx.ExecContext(p.ctx, "DROP TABLE temp.mapped_values")
		return e
	}
	prefix, e := p.rec.newBackupID()
	if e != nil {
		return e
	}
	// Use a separate namespace for unique scalar IDs on the first pass.
	for _, final := range []bool{false, true} {
		for _, m := range moves {
			from, target := m.old, prefix+m.old
			if final {
				from, target = target, m.to
			}
			args := []any{target, from}
			if m.blob {
				args = []any{[]byte(target), []byte(from)}
			}
			if _, e = tx.ExecContext(p.ctx, "UPDATE "+table+" SET "+column+"=? WHERE "+column+"=?", args...); e != nil {
				return e
			}
		}
	}
	return nil
}

func (p *referencePlan) stage(item portableItem, dir string, settings *contract.DataSettings) error {
	if e := p.policy(item.Policy); e != nil {
		return e
	}
	var refs []contract.DataReference
	if settings != nil && settings.Portable != nil {
		refs = settings.Portable.References
	}
	if len(item.Files) > maxPortableFiles {
		return ErrBackupCorrupt
	}
	if e := os.MkdirAll(filepath.Dir(dir), 0700); e != nil {
		return e
	}
	if e := os.Mkdir(dir, 0700); e != nil {
		return e
	}
	seen := map[string]bool{}
	for i := range item.Files {
		f := &item.Files[i]
		key := strings.ToLower(f.Path)
		if !portablePath(f.Path) || seen[key] || f.Size != int64(len(f.Content)) || f.SHA256 != portableHash(f.Content) {
			return ErrBackupCorrupt
		}
		seen[key] = true
		for _, cache := range settings.CachePaths() {
			if f.Path == cache || strings.HasPrefix(f.Path, cache+"/") {
				return ErrBackupCorrupt
			}
		}
		if err := p.rewriteJSON(f, refs); err != nil {
			return err
		}
	}
	clear(seen)
	for i := range item.Files {
		f := &item.Files[i]
		if err := p.ctx.Err(); err != nil {
			return err
		}
		parts := strings.Split(f.Path, "/")
		for i, v := range parts {
			stem := strings.TrimSuffix(v, ".json")
			if to, ok := p.hashes[stem]; ok {
				parts[i] = to + strings.TrimPrefix(v, stem)
			}
		}
		f.Path = strings.Join(parts, "/")
		key := strings.ToLower(f.Path)
		if seen[key] || f.SQLite != bytes.HasPrefix(f.Content, sqliteMagic) {
			return ErrBackupCorrupt
		}
		seen[key] = true
		var columns []contract.DataReference
		for _, ref := range refs {
			if ok, _ := path.Match(ref.File, f.Path); ok && ref.Table != "" {
				columns = append(columns, ref)
			}
		}
		if !f.SQLite {
			if len(columns) > 0 {
				return ErrBackupCorrupt
			}
			// Regular files, including provider secrets, stay in memory until
			// the fenced write to their final location.
			continue
		}
		file := filepath.Join(dir, f.Path)
		if e := os.MkdirAll(filepath.Dir(file), 0700); e != nil {
			return e
		}
		if e := writeBytes(file, f.Content); e != nil {
			return e
		}
		if len(columns) > 0 {
			if e := p.rewriteSQL(file, columns); e != nil {
				return errors.Join(ErrBackupCorrupt, e)
			}
		}
		version, e := checkSQLite(p.ctx, file)
		if e != nil || version != f.UserVersion {
			return ErrBackupCorrupt
		}
	}
	if e := p.rec.hook("portable-stage"); e != nil {
		return e
	}
	if e := makeCacheDirs(dir, settings.CachePaths()); e != nil {
		return e
	}
	return syncTree(dir)
}

func unique(in []string) []string { slices.Sort(in); return slices.Compact(in) }
func uniqueTargets(m map[string]string) bool {
	seen := map[string]bool{}
	for old, to := range m {
		if old == "" || to == "" || len(to) > 256 || len(old) > 256 || seen[to] || strings.TrimSpace(to) != to {
			return false
		}
		seen[to] = true
	}
	return true
}
