package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
)

var (
	// ErrUnknownKind is returned for a step whose kind is not registered.
	ErrUnknownKind = errors.New("workflows: unknown kind of step")
	// ErrNewerConfig is returned for a config written by a newer version of
	// the kind than this host has.
	ErrNewerConfig = errors.New("workflows: the step config is newer than this host")
	// ErrNotResumable is returned by Resume on a kind that never waits.
	ErrNotResumable = errors.New("workflows: this kind of step does not wait")
	// ErrNoTest is returned by Test on a kind that changes things outside the
	// run and has no test run.
	ErrNoTest = errors.New("workflows: this kind of step has no test run")
)

// Kind is the untyped view of a registered kind.
type Kind interface {
	Info() Info
	// Load decodes a stored config of the given version, migrating it first
	// when it is older. A version of zero means the current one.
	Load(raw json.RawMessage, version int) (Config, error)
	// Port edits a stored config for a file. It does nothing for a kind that
	// is no Porter.
	Port(cfg map[string]any, p Porting)
}

// Config is a decoded config bound to its kind. The engine calls it without
// knowing the config type.
type Config interface {
	Info() Info
	// Raw is the config encoded at the current version.
	Raw() json.RawMessage
	Validate(env Env) []Problem
	Ports(env Env) (in, out []fields.Field)
	Effects(env Env) Effects
	Run(ctx context.Context, env Env, in Values) (Result, error)
	// Resume returns ErrNotResumable for a kind that never waits.
	Resume(ctx context.Context, env Env, w Wait, s Signal) (Result, error)
	// Test runs the kind's test run, or Run for a kind that changes nothing
	// outside the run. It returns ErrNoTest otherwise.
	Test(ctx context.Context, env Env, in Values) (Result, error)
}

// Registry holds the kinds of a host. It is safe for concurrent reads
// after the kinds are registered.
type Registry struct {
	mu    sync.RWMutex
	kinds map[string]Kind
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry { return &Registry{kinds: map[string]Kind{}} }

// Register adds the kind n. It panics on an empty kind id, a version below 1
// or a kind registered twice: those are mistakes in the list of kinds, found
// on the first start.
func Register[C any](r *Registry, n Node[C]) {
	info := n.Info()
	if info.Kind == "" || info.Version < 1 {
		panic(fmt.Sprintf("workflows: kind %q has no id or a version below 1", info.Kind))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.kinds[info.Kind]; dup {
		panic(fmt.Sprintf("workflows: kind %q registered twice", info.Kind))
	}
	r.kinds[info.Kind] = &kind[C]{n: n, info: info}
}

// Kind returns the kind with the id.
func (r *Registry) Kind(id string) (Kind, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	k, ok := r.kinds[id]
	return k, ok
}

// Kinds lists the registered kinds, sorted by id.
func (r *Registry) Kinds() []Info {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Info, 0, len(r.kinds))
	for _, k := range r.kinds {
		out = append(out, k.Info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

// Load decodes the config of a stored step.
func (r *Registry) Load(kindID string, version int, raw json.RawMessage) (Config, error) {
	k, ok := r.Kind(kindID)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownKind, kindID)
	}
	return k.Load(raw, version)
}

type kind[C any] struct {
	n    Node[C]
	info Info
}

func (k *kind[C]) Info() Info { return k.info }

func (k *kind[C]) Load(raw json.RawMessage, version int) (Config, error) {
	if version == 0 {
		version = k.info.Version
	}
	if version > k.info.Version {
		return nil, fmt.Errorf("%w: %s config version %d, host knows %d", ErrNewerConfig, k.info.Kind, version, k.info.Version)
	}
	if version < k.info.Version {
		m, ok := k.n.(Migrator)
		if !ok {
			return nil, fmt.Errorf("workflows: %s cannot read config version %d", k.info.Kind, version)
		}
		next, err := m.Migrate(raw, version)
		if err != nil {
			return nil, fmt.Errorf("workflows: migrate %s config from version %d: %w", k.info.Kind, version, err)
		}
		raw = next
	}
	var c C
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			return nil, fmt.Errorf("workflows: read %s config: %w", k.info.Kind, err)
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, fmt.Errorf("workflows: read %s config: trailing data", k.info.Kind)
		}
	}
	enc, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("workflows: encode %s config: %w", k.info.Kind, err)
	}
	return &bound[C]{k: k, c: c, raw: enc}, nil
}

func (k *kind[C]) Port(cfg map[string]any, p Porting) {
	po, ok := k.n.(Porter)
	if !ok {
		return
	}
	// A config loads its keys in any case ("Send" is send), so a key that
	// Port removes must not survive in another case: give each key the
	// name of its field first.
	names := jsonNames[C]()
	for key, v := range cfg {
		for _, n := range names {
			if key != n && strings.EqualFold(key, n) {
				delete(cfg, key)
				if _, taken := cfg[n]; !taken {
					cfg[n] = v
				}
				break
			}
		}
	}
	po.Port(cfg, p)
}

// jsonNames are the JSON names of the fields of the struct C.
func jsonNames[C any]() []string {
	t := reflect.TypeFor[C]()
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch name {
		case "-":
			continue
		case "":
			name = f.Name
		}
		out = append(out, name)
	}
	return out
}

type bound[C any] struct {
	k   *kind[C]
	c   C
	raw json.RawMessage
}

func (b *bound[C]) Info() Info                             { return b.k.info }
func (b *bound[C]) Raw() json.RawMessage                   { return append(json.RawMessage(nil), b.raw...) }
func (b *bound[C]) Validate(env Env) []Problem             { return b.k.n.Validate(b.c, env) }
func (b *bound[C]) Ports(env Env) (in, out []fields.Field) { return b.k.n.Ports(b.c, env) }
func (b *bound[C]) Effects(env Env) Effects                { return b.k.n.Effects(b.c, env) }

func (b *bound[C]) Run(ctx context.Context, env Env, in Values) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return b.k.n.Run(ctx, env, b.c, in)
}

func (b *bound[C]) Resume(ctx context.Context, env Env, w Wait, s Signal) (Result, error) {
	r, ok := b.k.n.(Resumer[C])
	if !ok {
		return Result{}, ErrNotResumable
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return r.Resume(ctx, env, b.c, w, s)
}

func (b *bound[C]) Test(ctx context.Context, env Env, in Values) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if t, ok := b.k.n.(Tester[C]); ok {
		return t.Test(ctx, env, b.c, in)
	}
	if b.k.n.Effects(b.c, env).Changes() {
		return Result{}, ErrNoTest
	}
	return b.k.n.Run(ctx, env, b.c, in)
}
