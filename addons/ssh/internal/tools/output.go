// SPDX-License-Identifier: MIT
package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// Stages exist only inside this runtime. No remote text goes to disk or to
// the receipt journal. Admission accounts for active writers and for staged
// and in-transfer bytes together. A lost runtime loses its stages.
type outputStore struct {
	sync.Mutex
	used        int64
	file, total int64
	pending     map[string]*outputStage
	count       int
}
type outputStage struct {
	store                     *outputStore
	actor, mode, op, resource string
	generation                uint64
	buf                       bytes.Buffer
	reserved                  bool
	partial                   bool
	handle                    string
	timer                     *time.Timer
}

func (r *Runtime) WithOutputLimits(file, total int64) *Runtime {
	r.outputs.file = file
	r.outputs.total = total
	return r
}
func (r *Runtime) stage(env contract.Envelope) *outputStage {
	s := &r.outputs
	s.Lock()
	defer s.Unlock()
	if s.pending == nil {
		s.pending = map[string]*outputStage{}
		if s.file == 0 && s.total == 0 {
			s.file = 16 << 20
			s.total = 64 << 20
		}
	}
	x := &outputStage{store: s, actor: env.Authority.Actor.UserID, mode: env.Authority.Actor.Mode, resource: env.Request.ResourceID, op: env.Request.OperationID, generation: env.Request.Generation}
	if s.count < 128 {
		s.count++
		x.reserved = true
	}
	return x
}
func (x *outputStage) Write(p []byte) (int, error) {
	s := x.store
	s.Lock()
	defer s.Unlock()
	if !x.partial && x.reserved {
		room := max(int64(0), min(s.file-int64(x.buf.Len()), s.total-s.used))
		n := int(min(room, int64(len(p))))
		if n < len(p) {
			x.partial = true
		}
		x.buf.Write(p[:n])
		s.used += int64(n)
		if x.partial { // A transform write can itself end mid-rune. Trim the combined prefix.
			for x.buf.Len() > 0 {
				r, width := utf8.DecodeLastRune(x.buf.Bytes())
				if r != utf8.RuneError || width != 1 {
					break
				}
				x.buf.Truncate(x.buf.Len() - 1)
				s.used--
			}
		}
	} else if len(p) > 0 {
		x.partial = true
	}
	return len(p), nil
}
func (x *outputStage) release() { s := x.store; s.Lock(); defer s.Unlock(); x.releaseLocked() }
func (x *outputStage) releaseLocked() {
	if x.reserved {
		x.store.used -= int64(x.buf.Len())
		x.store.count--
		x.reserved = false
		x.buf = bytes.Buffer{}
	}
	delete(x.store.pending, x.handle)
}
func (x *outputStage) publish(name string) contract.OutputDescription {
	return x.publishAs(name+".txt", "text/plain")
}

// publishAs stages the bytes under the given file name and media type. The
// bytes are held and served unchanged.
func (x *outputStage) publishAs(name, mediaType string) contract.OutputDescription {
	s := x.store
	s.Lock()
	defer s.Unlock()
	var id [16]byte
	rand.Read(id[:])
	x.handle = "s" + hex.EncodeToString(id[:])
	s.pending[x.handle] = x
	x.timer = time.AfterFunc(5*time.Minute, func() {
		s.Lock()
		defer s.Unlock()
		if s.pending[x.handle] == x {
			x.releaseLocked()
		}
	})
	return contract.OutputDescription{Handle: x.handle, Name: name, Size: int64(x.buf.Len()), MediaType: mediaType}
}

type outputReader struct {
	*bytes.Reader
	x *outputStage
}

func (r *outputReader) Close() error { r.Reader = bytes.NewReader(nil); r.x.release(); return nil }
func (r *Runtime) OpenOutput(_ context.Context, env contract.Envelope, id string) (io.ReadCloser, error) {
	s := &r.outputs
	s.Lock()
	defer s.Unlock()
	x := s.pending[id]
	if x == nil || env.Authority.Scope != "output" || x.op != env.Request.OperationID || x.actor != env.Authority.Actor.UserID || x.mode != env.Authority.Actor.Mode || x.resource != env.Request.ResourceID || x.generation != env.Request.Generation {
		return nil, protocol.ErrNotFound
	}
	delete(s.pending, id)
	x.timer.Stop()
	return &outputReader{bytes.NewReader(x.buf.Bytes()), x}, nil
}
