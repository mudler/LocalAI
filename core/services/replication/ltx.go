// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/benbjohnson/litestream"
	"github.com/benbjohnson/litestream/file"
	"github.com/superfly/ltx"
)

// Every point names its complete restore plan. No pointer to another point
// can dangle when a predecessor expires. Limit the number of inputs to a
// restore (one file descriptor per segment) and the size of the local spool.
const maxSegments = 128

type Segment struct {
	MinTXID uint64   `json:"min_txid"`
	MaxTXID uint64   `json:"max_txid"`
	Size    int64    `json:"size"`
	SHA256  string   `json:"sha256"`
	Chunks  []string `json:"chunks"`
}

func (part Segment) object() File {
	return File{Kind: Bytes, Size: part.Size, SHA256: part.SHA256, Chunks: part.Chunks}
}

func (f File) objects(yield func(File) bool) {
	if f.Kind != SQLiteLTX {
		yield(f)
		return
	}
	for _, part := range f.LTX {
		if !yield(part.object()) {
			return
		}
	}
}

// The outer digest identifies the ordered LTX plan. Each segment has a
// normal byte digest. The primary never needs to rehash the live database.
func planHash(parts []Segment) string {
	b, _ := json.Marshal(parts)
	return digest(b)
}

func (f File) validateLTX() error {
	if len(f.LTX) == 0 || len(f.LTX) > maxSegments || len(f.Chunks) != 0 || f.Executable || f.Size < 512 || f.SHA256 != planHash(f.LTX) {
		return ErrInvalid
	}
	var last uint64
	for _, part := range f.LTX {
		if part.MinTXID == 0 || part.MinTXID != last+1 || part.MaxTXID < part.MinTXID ||
			part.Size < ltx.HeaderSize+ltx.TrailerSize || part.Size > 1<<50 ||
			!validHash.MatchString(part.SHA256) || !part.object().validChunks() {
			return ErrInvalid
		}
		last = part.MaxTXID
	}
	return nil
}

// Keep Litestream's temporary output and its file replica in a dedicated
// directory. Neither may collide with another path supplied by the sender.
func (s *Store) restoreLTX(ctx context.Context, f File, dest string) error {
	if err := f.validateLTX(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
		return ErrInvalid
	}
	dir, err := os.MkdirTemp(filepath.Dir(dest), ".ltx-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	client := file.NewReplicaClient(dir)
	var pageSize uint32
	var last ltx.Header
	for _, part := range f.LTX {
		path := client.LTXFilePath(0, ltx.TXID(part.MinTXID), ltx.TXID(part.MaxTXID))
		if err := s.materialize(ctx, part.object(), path); err != nil {
			return err
		}
		src, err := os.Open(path)
		if err != nil {
			return err
		}
		last, _, err = ltx.PeekHeader(src)
		_ = src.Close()
		if err != nil || last.Validate() != nil || uint64(last.MinTXID) != part.MinTXID || uint64(last.MaxTXID) != part.MaxTXID ||
			(pageSize != 0 && last.PageSize != pageSize) {
			return ErrCorrupt
		}
		pageSize = last.PageSize
	}
	if int64(last.Commit)*int64(last.PageSize) != f.Size {
		return ErrCorrupt
	}
	opt := litestream.NewRestoreOptions()
	opt.TXID = last.MaxTXID
	opt.OutputPath = filepath.Join(dir, "restored.db")
	// check() runs the same integrity and attachment checks for both formats.
	opt.IntegrityCheck = litestream.IntegrityCheckNone
	txid, err := litestream.NewReplicaWithClient(nil, client).RestoreWithTXID(ctx, opt)
	if err != nil {
		return fmt.Errorf("%w: restore LTX: %w", ErrCorrupt, err)
	}
	info, err := os.Stat(opt.OutputPath)
	if err != nil || info.Size() != f.Size || txid != opt.TXID {
		return ErrCorrupt
	}
	if err := os.Chmod(opt.OutputPath, 0600); err != nil {
		return err
	}
	return os.Rename(opt.OutputPath, dest)
}
