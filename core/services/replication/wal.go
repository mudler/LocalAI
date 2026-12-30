// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/mudler/LocalAI/pkg/fsperm"
)

// One lazily started child per active policy revision. Only requests for
// local plans are serialized. Uploads and verification proceed concurrently.
type walPool struct {
	ctx  context.Context
	base string
	mu   sync.Mutex
	dir  string
	cmd  *exec.Cmd
	in   *json.Encoder
	out  *json.Decoder
}

func (p *walPool) start() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if p.dir == "" {
		if p.dir, err = os.MkdirTemp(p.base, ".wal-*"); err != nil {
			return err
		}
		if err := fsperm.Restrict(p.dir); err != nil {
			_ = os.Remove(p.dir)
			p.dir = ""
			return err
		}
	}
	cmd := exec.CommandContext(p.ctx, executable, walWorkerArg)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	p.cmd, p.in, p.out = cmd, json.NewEncoder(stdin), json.NewDecoder(stdout)
	return nil
}

func (p *walPool) stop() {
	if p.cmd != nil {
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
		p.cmd = nil
	}
}

func (p *walPool) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stop()
	if p.dir != "" {
		_ = os.RemoveAll(p.dir)
		p.dir = ""
	}
}

var errWAL = errors.New("cannot capture SQLite WAL")

func (p *walPool) plan(ctx context.Context, source string) (walResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var reply walResponse
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	if p.cmd == nil {
		if err := p.start(); err != nil {
			return reply, fmt.Errorf("%w: %w", errWAL, err)
		}
	}
	err := p.in.Encode(walRequest{Source: source, Root: p.dir})
	if err == nil {
		err = p.out.Decode(&reply)
	}
	if err != nil {
		p.stop()
		return reply, fmt.Errorf("%w: %w", errWAL, err)
	}
	if reply.Failed {
		return reply, errWAL
	}
	return reply, nil
}

// The local replica spool contains immutable files until the next capture
// for this database. Reuse only a previously acknowledged segment with
// the same identity. Re-seeding, verification and retries re-read the bytes.
func (p *publisher) addWAL(name, src string) (bool, error) {
	plan, err := p.wal.plan(p.ctx, src)
	if err != nil || plan.Rollback {
		return false, err
	}
	f := File{Path: name, Kind: SQLiteLTX, Size: plan.Size}
	for _, piece := range plan.Parts {
		if err := p.ctx.Err(); err != nil {
			return false, err
		}
		key := "\x00ltx:" + piece.Path
		info, err := os.Lstat(piece.Path)
		if err != nil {
			return false, err
		}
		previous := p.previous[key]
		obj := previous.file
		if !previous.matches(info) {
			r, err := os.Open(piece.Path)
			if err != nil {
				return false, err
			}
			obj, err = p.chunk(name, Bytes, 0600, r)
			_ = r.Close()
			if err != nil {
				return false, err
			}
		}
		if p.current != nil {
			p.current[key] = fileStamp{info, obj}
		}
		f.LTX = append(f.LTX, Segment{MinTXID: piece.Min, MaxTXID: piece.Max, Size: obj.Size, SHA256: obj.SHA256, Chunks: obj.Chunks})
	}
	f.SHA256 = planHash(f.LTX)
	if err := f.validateLTX(); err != nil {
		return false, err
	}
	p.manifest.Files = append(p.manifest.Files, f)
	return true, nil
}

func (c *Coordinator) newWALPool(ctx context.Context) *walPool {
	return &walPool{ctx: ctx, base: filepath.Dir(c.path)}
}
