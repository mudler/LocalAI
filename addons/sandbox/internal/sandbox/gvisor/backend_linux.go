//go:build linux

package gvisor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
)

var _ sandbox.Backend = (*Backend)(nil)

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Create materializes the view, starts a sandbox and waits for its agent.
func (b *Backend) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	spec = spec.WithDefaults()
	if err := spec.Check(); err != nil {
		return nil, err
	}
	img, err := b.image(ctx, spec.Image)
	if err != nil {
		return nil, err
	}
	id := newID()
	dir := filepath.Join(b.opts.StateDir, id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	s := &sbx{b: b, id: id, dir: dir, img: img, env: spec.Env}
	fail := func(err error) (sandbox.Sandbox, error) {
		s.ports.close()
		_ = removeAll(dir)
		return nil, err
	}
	for _, d := range []string{"upper", "lower", "ctl", "runsc"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			return fail(err)
		}
	}
	s.st = state{View: spec.View, Actor: spec.Actor, Index: sandbox.UpperIndex{}, Image: img.Ref,
		CPUs: spec.CPUs, Memory: spec.Memory, Disk: spec.Disk, Ports: portList(spec.Ports)}
	if s.ports, err = servePorts(dir, spec.Ports); err != nil {
		return fail(err)
	}
	// Whether the sandbox shares its lower tree is decided here, once.
	var why error // why it does not, although it should
	if b.opts.Sharing.On() {
		if why = s.startShared(ctx); why == nil {
			b.opts.Sharing.Made(sharedbase.ModeShared, nil)
			return s, nil
		}
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if err := s.dropShared(); err != nil {
			return fail(errors.Join(why, err))
		}
	}
	started := time.Now()
	s.st.Base, err = spec.Store.Materialize(ctx, spec.View, filepath.Join(dir, "lower"))
	if err != nil {
		return fail(err)
	}
	log.Printf("gvisor: sandbox %s read the view: %d files in %s", id, countFiles(filepath.Join(dir, "lower")), time.Since(started).Round(time.Millisecond))
	if err := s.st.save(dir); err != nil {
		return fail(err)
	}
	if err := s.boot(ctx); err != nil {
		return fail(err)
	}
	b.opts.Sharing.Made(sharedbase.ModeCopy, why)
	return s, nil
}
