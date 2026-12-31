// SPDX-License-Identifier: MIT

package replication

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"gopkg.in/yaml.v3"
)

// RegisterValidator adds receiver-owned, versioned checks. No SQL or code
// from the primary is executed. A known format must have a supported version.
func (s *Store) RegisterValidator(format string, version uint64, v Validator) error {
	if !validID.MatchString(format) || version == 0 || v == nil {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.validators == nil {
		s.validators = make(map[string]map[uint64]Validator)
	}
	if s.validators[format] == nil {
		s.validators[format] = map[uint64]Validator{}
	}
	if s.validators[format][version] != nil {
		return ErrConflict
	}
	s.validators[format][version] = v
	return nil
}

// A rehearsal uses the same reader and validation path as an actual restore.
// Unstructured files can be verified with bounded memory and no scratch disk.
func (s *Store) check(ctx context.Context, m Manifest, into string) error {
	versions := s.validators[m.Format]
	validator := versions[m.Version]
	if versions != nil && validator == nil {
		return ErrUnsupported
	}
	scratch, err := os.MkdirTemp(filepath.Join(s.root, "staging"), "verify-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	if validator != nil && into == "" {
		into = scratch
	}
	entries := make(map[string]File, len(m.Files))
	for _, f := range m.Files {
		entries[f.Path] = f
	}
	for _, c := range m.Checks {
		if k := entries[c.Database].Kind; k != SQLite && k != SQLiteLTX {
			return ErrInvalid
		}
	}
	for _, f := range m.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.Kind == Reference || f.Kind == Link {
			continue
		}
		file := ""
		if into != "" {
			file = filepath.Join(into, filepath.FromSlash(f.Path))
		} else if f.Kind != Bytes {
			file = filepath.Join(scratch, "check")
		}
		if err := s.materialize(ctx, f, file); err != nil {
			return err
		}
		switch f.Kind {
		case Bolt:
			if err := checkBolt(file); err != nil {
				return err
			}
		case SQLite, SQLiteLTX:
			if _, err := recovery.CheckSQLite(ctx, file); err != nil {
				return fmt.Errorf("SQLite integrity: %w", err)
			}
			for _, c := range m.Checks {
				if c.Database == f.Path {
					if err := checkReferences(ctx, file, c, entries); err != nil {
						return err
					}
				}
			}
		case JSON, Model:
			if err := checkDocument(file, f.Kind); err != nil {
				return err
			}
		}
		if file != "" && into == "" {
			if err := os.Remove(file); err != nil {
				return err
			}
		}
	}
	if into != "" {
		if err := m.restoreAliases(into); err != nil {
			return err
		}
	}
	if validator != nil {
		if err := validator.Validate(ctx, m, os.DirFS(into)); err != nil {
			return fmt.Errorf("%w: %w", ErrCorrupt, err)
		}
	}
	return nil
}

type ValidateFunc func(context.Context, Manifest, fs.FS) error

func (v ValidateFunc) Validate(ctx context.Context, m Manifest, files fs.FS) error {
	return v(ctx, m, files)
}

func checkDocument(file string, kind Kind) error {
	r, err := os.Open(file)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if kind == JSON {
		decoder := json.NewDecoder(r)
		var b json.RawMessage
		if decoder.Decode(&b) != nil || decoder.Decode(&b) != io.EOF {
			return fmt.Errorf("%w: invalid JSON", ErrCorrupt)
		}
		return nil
	}
	var v yaml.Node
	if err := yaml.NewDecoder(r).Decode(&v); err != nil {
		return fmt.Errorf("%w: invalid model YAML", ErrCorrupt)
	}
	return nil
}

func (s *Store) materialize(ctx context.Context, f File, file string) error {
	if f.Kind == SQLiteLTX {
		return s.restoreLTX(ctx, f, file)
	}
	if file == "" {
		return s.writeFile(ctx, f, io.Discard)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if f.Executable {
		mode = 0700
	}
	dst, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	var w io.Writer = dst
	if f.Kind == Bytes && f.Size >= ChunkSize {
		w = sparseOutput{dst}
	}
	err = s.writeFile(ctx, f, w)
	if err == nil {
		err = dst.Truncate(f.Size)
	}
	if err == nil {
		err = dst.Sync()
	}
	return errors.Join(err, dst.Close())
}

// Restore large sparse volumes without expanding every run of zeros.
type sparseOutput struct{ *os.File }

var zeros [64 << 10]byte

func (w sparseOutput) Write(b []byte) (int, error) {
	if len(b) <= len(zeros) && bytes.Equal(b, zeros[:len(b)]) {
		_, err := w.Seek(int64(len(b)), io.SeekCurrent)
		return len(b), err
	}
	return w.File.Write(b)
}

func (s *Store) writeFile(ctx context.Context, f File, dst io.Writer) error {
	h := sha256.New()
	w := io.MultiWriter(h, dst)
	buf := make([]byte, min(f.Size, 64<<10))
	for i, key := range f.Chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := s.object(key)
		st, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return ErrMissing
		}
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return ErrCorrupt
		}
		src, err := os.Open(name)
		if err != nil {
			return err
		}
		part := sha256.New()
		n, err := io.CopyBuffer(io.MultiWriter(w, part), io.LimitReader(src, ChunkSize+1), buf)
		_ = src.Close()
		if err != nil {
			return err
		}
		if hex.EncodeToString(part.Sum(nil)) != key {
			// A quarantined object will be sent again on the next inventory.
			// A concurrent repair must not be moved out of the way.
			mu := &s.objects[key[0]%16]
			mu.Lock()
			defer mu.Unlock()
			if current, e := os.Lstat(name); e == nil && os.SameFile(current, st) {
				if err = os.Rename(name, name+".corrupt"); err != nil {
					return err
				}
			}
			return ErrCorrupt
		}
		if n != min(chunkSize(f.Kind), f.Size-int64(i)*chunkSize(f.Kind)) {
			return ErrCorrupt
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return ErrCorrupt
	}
	return nil
}

// Identifiers have already passed the strict SQL-name allowlist. Checks are
// confined to the staged database and references must be single filenames.
func checkReferences(ctx context.Context, file string, c Check, entries map[string]File) error {
	db, err := recovery.OpenSnapshot(file)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(ctx, "PRAGMA trusted_schema=OFF"); err != nil {
		return err
	}
	var tables int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", c.Table).Scan(&tables); err != nil {
		return err
	}
	if tables == 0 && c.Optional {
		return nil
	}
	if tables != 1 {
		return fmt.Errorf("%w: missing reference table", ErrCorrupt)
	}
	cols := "[" + c.Column + "]"
	if c.Digest != "" {
		cols += ", [" + c.Digest + "]"
	} else {
		cols += ", ''"
	}
	rows, err := db.QueryContext(ctx, "SELECT "+cols+" FROM ["+c.Table+"]")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name, hash string
		if err := rows.Scan(&name, &hash); err != nil {
			return err
		}
		if name == "" && c.Layout == "sha256" {
			continue
		}
		if !safeName(name) || strings.Contains(name, "/") {
			return ErrCorrupt
		}
		if c.Layout == "sha256" {
			if !validHash.MatchString(name) {
				return ErrCorrupt
			}
			hash = name
			name = path.Join(name[:2], name[2:4], name)
		}
		f, ok := entries[path.Join(c.Directory, name)]
		if !ok || f.Kind == Reference || (c.Digest != "" && hash == "") || (hash != "" && !bytes.EqualFold([]byte(f.SHA256), []byte(hash))) {
			return fmt.Errorf("%w: missing or mismatched attachment", ErrCorrupt)
		}
	}
	return rows.Err()
}
