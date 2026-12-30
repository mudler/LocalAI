// SPDX-License-Identifier: MIT

package replication

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/internal"
	"github.com/mudler/LocalAI/pkg/fsperm"
)

type fileStamp struct {
	info fs.FileInfo
	file File
}

type fileIndex map[string]fileStamp

type publisher struct {
	previous, current fileIndex
	wal               *walPool
	ctx               context.Context
	target            Target
	manifest          Manifest
	pending           map[string][]byte
	size              int
	scratch           string
	sent              int64
	buf               bytes.Buffer
}

// Publish sends chunks ahead of the manifest. A retry after a broken
// connection or a process restart negotiates only the missing chunks.
func Publish(ctx context.Context, target Target, source Provider, policy Policy) (Receipt, int64, error) {
	return publish(ctx, target, source, policy, nil, nil, nil)
}

func publish(ctx context.Context, target Target, source Provider, policy Policy, previous, current fileIndex, wal *walPool) (Receipt, int64, error) {
	d := source.Dataset()
	if err := validatePolicy(d, policy); err != nil {
		return Receipt{}, 0, err
	}
	p := &publisher{previous: previous, current: current, ctx: ctx, target: target, pending: map[string][]byte{}}
	if policy.Continuous {
		if wal == nil {
			wal = &walPool{ctx: ctx}
			defer wal.close()
		}
		p.wal = wal
	}
	p.manifest = Manifest{Envelope: Envelope{Protocol: Protocol, Dataset: d.ID, Format: d.Format, Version: d.Version, Mode: policy.Mode, SourceVersion: internal.Version, RetentionDays: policy.RetentionDays}, Dependencies: d.Dependencies}
	// Capture may transfer chunks immediately. Reject non-transfer policies
	// and invalid provider metadata before a custom adapter sees a writer.
	if err := p.manifest.validateHeader(); err != nil {
		return Receipt{}, 0, err
	}
	v, validate := source.(Validator)
	if validate {
		dir, err := os.MkdirTemp("", "localai-validate-*")
		if err != nil {
			return Receipt{}, 0, err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		if err := fsperm.Restrict(dir); err != nil {
			return Receipt{}, 0, err
		}
		p.scratch = dir
	}
	if err := source.Capture(ctx, policy, p); err != nil {
		return Receipt{}, p.sent, err
	}
	slices.SortFunc(p.manifest.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	raw, err := p.manifest.encode()
	if err != nil {
		return Receipt{}, p.sent, err
	}
	if validate {
		if err := p.manifest.restoreAliases(p.scratch); err != nil {
			return Receipt{}, p.sent, err
		}
		if err := v.Validate(ctx, p.manifest, os.DirFS(p.scratch)); err != nil {
			return Receipt{}, p.sent, err
		}
	}
	if err := p.flush(); err != nil {
		return Receipt{}, p.sent, err
	}
	receipt, err := target.Commit(ctx, p.manifest)
	if err == nil && (receipt.Created.IsZero() || receipt.Verified.Before(receipt.Created) || !p.manifest.receipt(digest(raw), receipt.Created).samePoint(receipt)) {
		err = ErrCorrupt
	}
	return receipt, p.sent, err
}

func (p *publisher) Inventory(name string, size int64, sum string) error {
	if !safeName(name) || size < 0 || !validHash.MatchString(sum) {
		return ErrInvalid
	}
	p.manifest.Files = append(p.manifest.Files, File{Path: name, Kind: Reference, Size: size, SHA256: sum})
	return nil
}

func (p *publisher) Check(c Check) { p.manifest.Checks = append(p.manifest.Checks, c) }

func (p *publisher) Add(name string, kind Kind, mode fs.FileMode, src io.Reader) error {
	if !safeName(name) || kind == Reference || kind == SQLiteLTX {
		return ErrInvalid
	}
	if p.scratch != "" {
		dst := filepath.Join(p.scratch, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		src = io.TeeReader(src, f)
	}
	f, err := p.chunk(name, kind, mode, src)
	if err != nil {
		return err
	}
	p.manifest.Files = append(p.manifest.Files, f)
	return nil
}

func (p *publisher) chunk(name string, kind Kind, mode fs.FileMode, src io.Reader) (File, error) {
	f := File{Path: name, Kind: kind, Executable: mode&0111 != 0}
	h := sha256.New()
	for {
		if err := p.ctx.Err(); err != nil {
			return File{}, err
		}
		// Reuse the read buffer across the dataset, including short files.
		p.buf.Reset()
		_, err := p.buf.ReadFrom(io.LimitReader(src, chunkSize(kind)))
		chunk := p.buf.Bytes()
		if err != nil {
			return File{}, err
		}
		if len(chunk) == 0 {
			break
		}
		h.Write(chunk)
		key := digest(chunk)
		f.Size += int64(len(chunk))
		f.Chunks = append(f.Chunks, key)
		if _, ok := p.pending[key]; !ok {
			p.pending[key] = bytes.Clone(chunk)
			p.size += len(chunk)
		}
		if p.size >= 16<<20 || len(p.pending) >= maxBatch {
			if err := p.flush(); err != nil {
				return File{}, err
			}
		}
		if int64(len(chunk)) < chunkSize(kind) {
			break
		}
	}
	f.SHA256 = hex.EncodeToString(h.Sum(nil))
	return f, nil
}

func (p *publisher) flush() error {
	if len(p.pending) == 0 {
		return nil
	}
	keys := make([]string, 0, len(p.pending))
	for key := range p.pending {
		keys = append(keys, key)
	}
	missing, err := p.target.Missing(p.ctx, keys)
	if err != nil {
		return err
	}
	for _, key := range missing {
		chunk, ok := p.pending[key]
		if !ok {
			return fmt.Errorf("%w: unexpected requested chunk", ErrInvalid)
		}
		if err := p.target.Put(p.ctx, key, chunk); err != nil {
			return err
		}
		p.sent += int64(len(chunk))
		delete(p.pending, key)
	}
	clear(p.pending)
	p.size = 0
	return nil
}

// Large stable blobs need not be reread on a live poll just because a
// configuration file changed. The index is private to this process. Explicit
// syncs, verification, restarts and retries always rebuild it from bytes.
func (prev fileStamp) matches(info fs.FileInfo) bool {
	return prev.info != nil && os.SameFile(prev.info, info) && prev.info.Mode() == info.Mode() && prev.info.Size() == info.Size() && prev.info.ModTime().Equal(info.ModTime())
}

func (p *publisher) reuse(name string, info fs.FileInfo, copyBytes bool) bool {
	prev := p.previous[name]
	if p.scratch != "" || (prev.file.Kind == Reference) == copyBytes || !prev.matches(info) {
		return false
	}
	p.manifest.Files = append(p.manifest.Files, prev.file)
	p.current[name] = prev
	return true
}

// Workspace object names are their SHA-256 digests. Keep just their
// verified file descriptions, without a second local cache of the bytes.
func (p *publisher) reuseObject(name, sha string) bool {
	prev, ok := p.previous[name]
	if !ok || p.scratch != "" || prev.file.Kind != Bytes || prev.file.SHA256 != sha {
		return false
	}
	p.manifest.Files = append(p.manifest.Files, prev.file)
	p.current[name] = prev
	return true
}

func (p *publisher) remember(name string, info fs.FileInfo) {
	f := p.manifest.Files[len(p.manifest.Files)-1]
	if f.Path == name && (f.Kind == Bytes || f.Kind == Reference || f.Kind == Model || f.Kind == JSON) && (p.wal != nil || info == nil || f.Size >= ChunkSize) {
		p.current[name] = fileStamp{info, f}
	}
}

func (p *publisher) SkipLink() { p.manifest.SkippedLinks++ }
