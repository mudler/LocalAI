// SPDX-License-Identifier: MIT

// Package backends chooses the backend that runs the code of the chats, and
// keeps the administrator's choice. The rules:
//
//   - "auto" picks KVM, then gVisor, then VZ (Virtualization.framework, on a
//     Mac), then nothing. It never picks the host backend, not even as the
//     last resort.
//   - An explicit choice is never replaced by another when it does not work:
//     the tools then say they cannot run, and the status says why.
//   - The host backend runs code on the host with no isolation. It can be
//     chosen only after its confirmation phrase was typed, and the
//     confirmation is forgotten when another choice is made.
package backends

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/runner"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/atomicfile"
)

// Setting is a choice of backend.
type Setting string

// The choices.
const (
	Auto   Setting = "auto"
	GVisor Setting = "gvisor"
	KVM    Setting = "kvm"
	VZ     Setting = "vz"
	Off    Setting = "off"
	Host   Setting = "host"
)

// HostPhrase is what an administrator types to accept that commands will run
// on the host with no isolation.
const HostPhrase = "I understand that commands run on this host without isolation"

// Errors.
var (
	ErrUnknown      = errors.New("unknown backend")
	ErrNotConfirmed = errors.New("the host backend needs its confirmation phrase")
)

// The start limit is how long a call may wait for its sandbox to be ready:
// the check for changed files, and making, waking or refreshing it (see
// runner.Options.PrepareBudget). The wait for the previous command of the chat
// comes on top, and both are part of the action call, so the largest value
// leaves room in contract.ActTimeout for the command itself.
const (
	DefaultStartLimit = runner.DefaultPrepareBudget
	MinStartLimit     = time.Minute
	MaxStartLimit     = contract.ActTimeout - runner.DefaultLockBudget - 3*time.Minute
)

// ErrStartLimit refuses a start limit outside its range.
var ErrStartLimit = fmt.Errorf("the start limit must be a whole number of minutes from %d to %d",
	MinStartLimit/time.Minute, MaxStartLimit/time.Minute)

func validStartLimit(d time.Duration) bool {
	return d >= MinStartLimit && d <= MaxStartLimit && d%time.Minute == 0
}

// StartLimitStatus is the start limit and its range, in minutes.
type StartLimitStatus struct {
	Minutes int `json:"minutes"`
	Min     int `json:"min"`
	Max     int `json:"max"`
	Default int `json:"default"`
}

// probeTTL is how long a failed probe is remembered.
const probeTTL = 30 * time.Second

// Options configures a Selector. Each constructor returns a backend or an
// error that wraps sandbox.ErrUnsupported, with the reason in its text.
type Options struct {
	DataDir string
	KVM     func() (sandbox.Backend, error)
	GVisor  func() (sandbox.Backend, error)
	VZ      func() (sandbox.Backend, error)
	Host    func() (sandbox.Backend, error)
	Now     func() time.Time
	// Sharing says what each backend does with shared trees. nil is
	// sharedbase.Backends().
	Sharing sharedbase.Policy
}

// Selector picks the backend for each call.
type Selector struct {
	o        Options
	path     string
	mu       sync.Mutex
	set      settings
	held     map[Setting]sandbox.Backend
	failed   map[Setting]probeFailure
	loadNote string
	// sharing counts, for each backend, how its sandboxes got their files.
	// Open fills it and nothing writes it afterwards.
	sharing map[Setting]*sharedbase.Sharing
}

type settings struct {
	Backend       Setting `json:"backend"`
	HostConfirmed bool    `json:"hostConfirmed,omitempty"`
	// StartLimitMinutes is 0 for the default.
	StartLimitMinutes int `json:"startLimitMinutes,omitempty"`
	// SharedBase is nil while the administrator never chose, so that a later
	// release can change the default without changing a saved "off".
	SharedBase *bool `json:"sharedBase,omitempty"`
	// SharedBaseBackends names the backends that could share when a saved
	// "on" was chosen; it turns on no other. A file without it is from a
	// release in which KVM could not share.
	SharedBaseBackends []string `json:"sharedBaseBackends,omitempty"`
}

// sharedBefore are the backends of a saved "on" without SharedBaseBackends.
var sharedBefore = []string{string(GVisor), string(VZ)}

type probeFailure struct {
	err error
	at  time.Time
}

// Open reads the saved choice. A missing file means "auto"; a broken file is
// ignored and said in the status.
func Open(o Options) (*Selector, error) {
	if o.DataDir == "" || o.KVM == nil || o.GVisor == nil || o.VZ == nil || o.Host == nil {
		return nil, errors.New("backends: DataDir and the four constructors are required")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sharing == nil {
		o.Sharing = sharedbase.Backends()
	}
	s := &Selector{o: o, sharing: map[Setting]*sharedbase.Sharing{}, path: filepath.Join(o.DataDir, "settings.json"), held: map[Setting]sandbox.Backend{}, failed: map[Setting]probeFailure{}}
	for _, b := range []Setting{KVM, GVisor, VZ, Host} {
		s.sharing[b] = s.newSharing(b)
	}
	s.set = settings{Backend: Auto}
	raw, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var f settings
		if json.Unmarshal(raw, &f) != nil || !valid(f.Backend) {
			s.loadNote = "The saved choice could not be read, so the backend is chosen automatically."
		} else if f.Backend == Host && !f.HostConfirmed {
			s.loadNote = "The saved choice was the host backend without its confirmation, so the backend is chosen automatically."
		} else {
			s.set = f
		}
		// Kept even when the backend choice was not: they are separate.
		s.set.StartLimitMinutes = 0
		if m := f.StartLimitMinutes; m >= int(MinStartLimit/time.Minute) && m <= int(MaxStartLimit/time.Minute) {
			s.set.StartLimitMinutes = m
		}
		s.set.SharedBase, s.set.SharedBaseBackends = f.SharedBase, f.SharedBaseBackends
	}
	return s, nil
}

func valid(b Setting) bool {
	switch b {
	case Auto, GVisor, KVM, VZ, Off, Host:
		return true
	}
	return false
}

func (s *Selector) save() error {
	if err := os.MkdirAll(s.o.DataDir, 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(s.set)
	return atomicfile.Write(s.path, raw, 0o600)
}

func (s *Selector) ctor(b Setting) func() (sandbox.Backend, error) {
	switch b {
	case KVM:
		return s.o.KVM
	case GVisor:
		return s.o.GVisor
	case VZ:
		return s.o.VZ
	case Host:
		return s.o.Host
	}
	return nil
}

// get returns the running backend of a kind, starting it when needed. A kind
// that failed is not tried again until probeTTL has passed. The lock is held.
func (s *Selector) get(b Setting) (sandbox.Backend, error) {
	if h, ok := s.held[b]; ok {
		return h, nil
	}
	if f, ok := s.failed[b]; ok && s.o.Now().Sub(f.at) < probeTTL {
		return nil, f.err
	}
	h, err := s.ctor(b)()
	if err != nil {
		s.failed[b] = probeFailure{err: err, at: s.o.Now()}
		return nil, err
	}
	delete(s.failed, b)
	s.held[b] = h
	return h, nil
}

// closeExcept closes every running backend but keep. The lock is held.
func (s *Selector) closeExcept(keep Setting) {
	for k, h := range s.held {
		if k == keep {
			continue
		}
		if c, ok := h.(interface{ Close() error }); ok {
			_ = c.Close()
		}
		delete(s.held, k)
	}
}

// plan lists the kinds to try for a setting, in order. The lock is held.
func (s *Selector) plan() []Setting {
	switch s.set.Backend {
	case Auto:
		return []Setting{KVM, GVisor, VZ}
	case KVM, GVisor, VZ:
		return []Setting{s.set.Backend}
	case Host:
		if s.set.HostConfirmed {
			return []Setting{Host}
		}
	}
	return nil
}

// Backend returns the backend to run a call on, or runner.ErrNoSandbox when
// there is none.
func (s *Selector) Backend() (sandbox.Backend, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.plan() {
		b, err := s.get(k)
		if err == nil {
			s.closeExcept(k)
			return b, nil
		}
		if !errors.Is(err, sandbox.ErrUnsupported) {
			return nil, err
		}
	}
	s.closeExcept("")
	return nil, runner.ErrNoSandbox
}

// Warm starts the backend the next call would use, without a call. A backend
// stops the sandboxes that an earlier process left when it starts, so the
// add-on warms the selector at startup: after a crash or a kill the leftovers
// are removed at once and not at the first tool call, which may never come.
// A backend that cannot start is left to Status and to the next call.
func (s *Selector) Warm() {
	_, _ = s.Backend()
}

// ErrNoImages says the backend in use keeps no images (the host backend), or
// there is none.
var ErrNoImages = errors.New("the backend in use keeps no images")

// ImageCache returns the image cache of the backend in use, for the profile
// delivery. The host backend has none.
func (s *Selector) ImageCache() (sandbox.ImageCache, error) {
	b, err := s.Backend()
	if err != nil {
		return nil, err
	}
	if c, ok := b.(sandbox.ImageCache); ok {
		return c, nil
	}
	return nil, ErrNoImages
}

// Set saves the choice. The host needs its confirmation first; any other choice
// forgets it.
func (s *Selector) Set(b Setting) error {
	if !valid(b) {
		return fmt.Errorf("%w: %q", ErrUnknown, b)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := settings{Backend: b, HostConfirmed: s.set.HostConfirmed && b == Host, StartLimitMinutes: s.set.StartLimitMinutes,
		SharedBase: s.set.SharedBase, SharedBaseBackends: s.set.SharedBaseBackends}
	if b == Host {
		if !s.set.HostConfirmed {
			return ErrNotConfirmed
		}
		// Say now why it cannot run, rather than at the first call.
		if _, err := s.get(Host); err != nil {
			return errors.New(reason(err))
		}
	}
	prev := s.set
	s.set = next
	if err := s.save(); err != nil {
		s.set = prev
		return err
	}
	s.closeExcept(first(s.plan()))
	return nil
}

func first(l []Setting) Setting {
	if len(l) == 0 {
		return ""
	}
	return l[0]
}

// StartLimit is the start limit in effect.
func (s *Selector) StartLimit() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startLimit()
}

func (s *Selector) startLimit() time.Duration {
	if s.set.StartLimitMinutes == 0 {
		return DefaultStartLimit
	}
	return time.Duration(s.set.StartLimitMinutes) * time.Minute
}

// SetStartLimit saves the start limit. It applies from the next call, and no
// sandbox is stopped for it.
func (s *Selector) SetStartLimit(d time.Duration) error {
	if !validStartLimit(d) {
		return ErrStartLimit
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.set
	s.set.StartLimitMinutes = int(d / time.Minute)
	if err := s.save(); err != nil {
		s.set = prev
		return err
	}
	return nil
}

// Sharing is what the backend of kind b asks when it makes a sandbox. It takes
// no lock: a constructor calls it while get holds it.
func (s *Selector) Sharing(b Setting) *sharedbase.Sharing { return s.sharing[b] }

func (s *Selector) newSharing(b Setting) *sharedbase.Sharing {
	return &sharedbase.Sharing{Enabled: func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.o.Sharing.On(s.sharedChoice(string(b)), string(b))
	}}
}

// SetSharedBase saves whether new sandboxes share their files. Running
// sandboxes keep their mode.
func (s *Selector) SetSharedBase(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.set
	s.set.SharedBase, s.set.SharedBaseBackends = &on, nil
	if on {
		for name, sup := range s.o.Sharing {
			if sup.Able {
				s.set.SharedBaseBackends = append(s.set.SharedBaseBackends, name)
			}
		}
		slices.Sort(s.set.SharedBaseBackends)
	}
	if err := s.save(); err != nil {
		s.set = prev
		return err
	}
	return nil
}

// sharedChoice is the saved choice as it holds for backend: an "on" that was
// chosen when backend could not share is no choice about it. An "off" holds
// for every backend. The caller holds mu.
func (s *Selector) sharedChoice(backend string) *bool {
	on := s.set.SharedBase
	if on == nil || !*on {
		return on
	}
	chosen := s.set.SharedBaseBackends
	if chosen == nil {
		chosen = sharedBefore
	}
	if !slices.Contains(chosen, backend) {
		return nil
	}
	return on
}

// SharedBaseStatus is what the administrator sees of shared trees.
type SharedBaseStatus struct {
	// Supported says the backend in use can share.
	Supported bool `json:"supported"`
	// Enabled says a new sandbox shares.
	Enabled bool `json:"enabled"`
	// Chosen says the administrator chose; false means the default holds.
	Chosen bool `json:"chosen"`
	// The sandboxes made since the add-on started.
	sharedbase.Stats
}

// ConfirmHost records that the phrase was typed. It does not choose the host.
func (s *Selector) ConfirmHost(phrase string) error {
	if phrase != HostPhrase {
		return ErrNotConfirmed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.set
	s.set.HostConfirmed = true
	if err := s.save(); err != nil {
		s.set = prev
		return err
	}
	return nil
}

// reason is the sentence for a failed backend, without the error class.
func reason(err error) string {
	r := strings.TrimPrefix(err.Error(), sandbox.ErrUnsupported.Error()+": ")
	// The backend names its Go function for the profile; an administrator needs
	// the exact commands. The add-on ships the tool next to runsc.
	if i := strings.Index(r, "gvisor.Profile("); i >= 0 {
		if j := strings.Index(r[i:], ")"); j >= 0 {
			path := strings.Trim(r[i+len("gvisor.Profile("):i+j], `"`)
			tool := "gvisor-profile"
			if p := filepath.Join(filepath.Dir(path), "gvisor-profile"); fileExists(p) {
				tool = p
			}
			r = r[:i] + "the profile of " + path + ". Ubuntu 24.04 and later need it because AppArmor blocks user namespaces for unknown programs. " +
				"Run this once as root on the machine that runs the add-on: `" + tool + " " + path +
				" > /etc/apparmor.d/localai-runsc && apparmor_parser -r /etc/apparmor.d/localai-runsc`" + r[i+j+1:]
			r = strings.TrimSuffix(strings.TrimSpace(r), " returns")
		}
	}
	if strings.Contains(r, "must not run as root") {
		r += ". The official LocalAI image starts as an unprivileged user unless LOCALAI_RUN_AS_ROOT=true is set; elsewhere, start LocalAI from an account that is not root"
	}
	return r
}

// BackendState is one backend as the status shows it.
type BackendState struct {
	Name   string `json:"name"`
	Usable bool   `json:"usable"`
	// Reason says what is missing and how to fix it, for a backend that is not
	// usable.
	Reason string `json:"reason,omitempty"`
}

// Status is what the administrator sees.
type Status struct {
	Setting       Setting        `json:"setting"`
	Active        string         `json:"active"`
	Backends      []BackendState `json:"backends"`
	HostConfirmed bool           `json:"hostConfirmed"`
	// HostNotice is true while commands run on the host with no isolation. The
	// page shows it for as long as it is true.
	HostNotice bool   `json:"hostNotice"`
	Note       string `json:"note,omitempty"`
	// StartLimit is how long a call may wait for its sandbox.
	StartLimit StartLimitStatus `json:"startLimit"`
	// SharedBase is about the backend in use.
	SharedBase SharedBaseStatus `json:"sharedBase"`
}

// Status probes every backend and says which one runs now.
func (s *Selector) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{Setting: s.set.Backend, HostConfirmed: s.set.HostConfirmed, Note: s.loadNote, StartLimit: StartLimitStatus{
		Minutes: int(s.startLimit() / time.Minute), Default: int(DefaultStartLimit / time.Minute),
		Min: int(MinStartLimit / time.Minute), Max: int(MaxStartLimit / time.Minute),
	}}
	for _, k := range []Setting{KVM, GVisor, VZ, Host} {
		_, held := s.held[k]
		b, err := s.get(k)
		if err == nil && !held {
			// A probe of a backend nobody chose must not keep its lock.
			if c, ok := b.(interface{ Close() error }); ok {
				_ = c.Close()
			}
			delete(s.held, k)
		}
		bs := BackendState{Name: string(k), Usable: err == nil}
		if err != nil {
			bs.Reason = reason(err)
		}
		st.Backends = append(st.Backends, bs)
	}
	for _, k := range s.plan() {
		if _, err := s.get(k); err == nil {
			st.Active = string(k)
			break
		}
	}
	active := Setting(st.Active)
	st.SharedBase = SharedBaseStatus{
		Supported: s.o.Sharing[st.Active].Able,
		Enabled:   s.o.Sharing.On(s.sharedChoice(st.Active), st.Active),
		Chosen:    s.sharedChoice(st.Active) != nil,
		Stats:     s.sharing[active].Stats(),
	}
	st.HostNotice = st.Active == string(Host)
	return st
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}
