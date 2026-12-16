// SPDX-License-Identifier: MIT

// Package stagedcollector is the storage reclaim of the models that a
// frontend staged to a distributed worker. The unit is one staged model with
// all its files, and the least recently used one goes first.
//
// The store deletes only files whose bytes the worker received from a
// frontend. A file that the worker or a backend downloaded or created is never
// deleted. A file that the frontend only asked about is remembered as used by
// that model, so that another model that did receive it does not delete it.
// Before a delete the store checks for a shared directory, see Shared.
package stagedcollector

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/xlog"
)

const (
	rootModels = "models"
	rootCache  = "cache"

	// presencePrefix starts the name of the file by which a worker says that
	// it uses a directory. Two workers on one directory must delete nothing:
	// each sees only its own backends.
	presencePrefix = ".localai-worker-"
	// presenceFresh is how long the presence file of another worker counts.
	presenceFresh = 10 * time.Minute
	// staleAfter is the age at which a presence or probe file of someone else
	// is removed. A worker that runs rewrites its presence file every minute.
	staleAfter = 24 * time.Hour
	// refreshEvery is how often the store asks the frontend for the last use.
	// A replica that is unloaded leaves no record behind, so this is also the
	// precision of the last use.
	refreshEvery = time.Minute
	// expectFor is how long the bytes of an admitted model that have not
	// started to arrive stay reserved after its last transfer. The frontend
	// hashes the next file in between.
	expectFor = 2 * time.Minute

	queryTimeout = 20 * time.Second
)

// sidecars are the files that belong to a staged file.
var sidecars = []string{".sha256", ".sha256.target"}

// Options configure a Store.
type Options struct {
	// ModelsRoot receives the files of the HTTP transfer.
	ModelsRoot string
	// CacheRoot is the object storage cache, or "" without object storage.
	CacheRoot string
	// StatePath is the file that keeps the record over a restart.
	StatePath string
	// NodeID names this worker in its presence file.
	NodeID string
	// Query asks the frontend. Without an answer nothing is deleted.
	Query func(context.Context, workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error)
	// Busy reports that a model has a backend process or a load on this
	// worker. A request in flight implies a process. Nil protects every model.
	Busy func(model string) bool
	// Settings are the limits as the operator wrote them. SetSettings changes
	// them while the store runs.
	Settings reclaim.Settings
	// Interval is the time between two background checks.
	Interval time.Duration
	// Grace protects a model whose files were received or asked about that
	// short ago. Zero is reclaim.DefaultGracePeriod.
	Grace time.Duration
	// Stamp writes a presence file and returns the modification time the file
	// system gave it. Specs replace it.
	Stamp func(path string) (time.Time, error)
	// Now and DiskUsage replace the clock and the disk query in specs.
	Now       func() time.Time
	DiskUsage func(path string) (free, total int64, err error)
}

// record is what the store keeps for one model.
type record struct {
	// LastUsed is the last inference use the frontend reported, or the last
	// time the files were staged when that is later.
	LastUsed time.Time `json:"last_used"`
	// StagedAt is the last time a file was received or asked about.
	StagedAt time.Time `json:"staged_at"`
	// Files are "<root>:<path below the root>" of the files received.
	Files []string `json:"files"`
	// Uses are files the model asked about and did not receive. They are
	// never deleted for this model, and keep another model from deleting them.
	Uses []string `json:"uses,omitempty"`

	transfers int
}

// reservation is one running transfer.
type reservation struct {
	path string
	want int64
}

// expectation is the part of an admitted model that has not started yet.
type expectation struct {
	bytes int64
	until time.Time
}

// block says why nothing is deleted although the category is on.
type block struct{ code, why string }

// Store records the staged models of a worker and reclaims them. It is the
// reclaim.Collector of the models category.
type Store struct {
	o   Options
	enf *reclaim.Enforcer

	// admit makes the check and the reservation of a transfer one step.
	admit sync.Mutex

	settingsMu sync.RWMutex
	settings   reclaim.Settings

	// mu guards what follows. It is held during a delete, so that a transfer
	// that asks about a file sees it either before or after the delete.
	mu           sync.Mutex
	models       map[string]*record
	reservations map[*reservation]struct{}
	expected     map[string]expectation
	blocked      block
	// noPresence: the cluster runs in shared-models mode, where no worker
	// reclaims, so no presence file is needed.
	noPresence  bool
	reclaimable int64
	// listed and listErr are what the last listing found.
	listed  []workerctl.StagedModelInfo
	listErr error
	// gen counts the changes of the settings. Every listed item carries the
	// value its listing started with, so a plan made with settings that
	// changed meanwhile deletes nothing, whatever else lists in between.
	gen atomic.Int64
}

var _ reclaim.Collector = (*Store)(nil)

type source struct{ s *Store }

func (s source) Interval() time.Duration { return s.s.o.Interval }

func (s source) Settings(c reclaim.Category) reclaim.Settings {
	if c == reclaim.CategoryModels {
		return s.s.Settings()
	}
	return reclaim.Settings{}
}

// New opens the store and reads the record of an earlier run.
func New(o Options) (*Store, error) {
	if o.ModelsRoot == "" || o.StatePath == "" {
		return nil, errors.New("staged models store needs a models directory and a state file")
	}
	if o.Grace == 0 {
		o.Grace = reclaim.DefaultGracePeriod
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.DiskUsage == nil {
		o.DiskUsage = reclaim.DiskSpace
	}
	o.ModelsRoot = filepath.Clean(o.ModelsRoot)
	if o.CacheRoot != "" {
		o.CacheRoot = filepath.Clean(o.CacheRoot)
	}
	s := &Store{o: o, settings: o.Settings, models: map[string]*record{},
		reservations: map[*reservation]struct{}{}, expected: map[string]expectation{}}
	if s.o.Stamp == nil {
		s.o.Stamp = func(path string) (time.Time, error) {
			// A truncating write, not a change of times: the file system
			// then sets the time with its own clock, the one other markers
			// carry. It is empty, so a full disk does not stop it.
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				return time.Time{}, err
			}
			info, err := os.Stat(path)
			if err != nil {
				return time.Time{}, err
			}
			return info.ModTime(), nil
		}
	}
	data, err := os.ReadFile(o.StatePath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("reading the record of staged models: %w", err)
	default:
		if err := json.Unmarshal(data, &s.models); err != nil {
			// Files with no record are left alone, so starting empty is safe.
			xlog.Warn("The record of staged models cannot be read; the files it named are left alone", "path", o.StatePath, "error", err)
			s.models = map[string]*record{}
		}
	}
	if err := s.replay(); err != nil {
		return nil, fmt.Errorf("reading the journal of staged models: %w", err)
	}
	s.enf = reclaim.NewEnforcer(source{s}, reclaim.WithClock(o.Now), reclaim.WithDiskStat(o.DiskUsage))
	s.enf.Register(s)
	return s, nil
}

// Enforcer is the enforcer of the models category over this store.
func (s *Store) Enforcer() *reclaim.Enforcer { return s.enf }

// Settings are the limits in force.
func (s *Store) Settings() reclaim.Settings {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.settings
}

// SetSettings changes the limits. They apply at the next check and transfer.
func (s *Store) SetSettings(st reclaim.Settings) {
	s.settingsMu.Lock()
	if s.settings != st {
		s.settings = st
		s.gen.Add(1)
	}
	s.settingsMu.Unlock()
	if !st.Enabled {
		s.mu.Lock()
		s.reclaimable = 0
		s.mu.Unlock()
	}
}

// Category is reclaim.CategoryModels.
func (s *Store) Category() reclaim.Category { return reclaim.CategoryModels }

// DiskPath is the directory the transfers of this worker write to.
func (s *Store) DiskPath() string {
	if s.o.CacheRoot != "" {
		return s.o.CacheRoot
	}
	return s.o.ModelsRoot
}

func (s *Store) roots() []string {
	if s.o.CacheRoot == "" {
		return []string{s.o.ModelsRoot}
	}
	return []string{s.o.ModelsRoot, s.o.CacheRoot}
}

func (s *Store) rootDir(root string) string {
	if root == rootCache {
		return s.o.CacheRoot
	}
	return s.o.ModelsRoot
}

// fileDir is the directory of the files of a model below a root.
func fileDir(root, model string) string {
	if root == rootCache {
		return storage.ModelKeyPrefix + model
	}
	return model
}

// locate gives the record form of path, which must be a file in the staging
// directory of model.
func (s *Store) locate(model, path string) (string, bool) {
	if model == "" || model == "." || !filepath.IsLocal(filepath.FromSlash(model)) {
		return "", false
	}
	for _, root := range []string{rootCache, rootModels} {
		dir := s.rootDir(root)
		if dir == "" {
			continue
		}
		rel, err := filepath.Rel(dir, filepath.Clean(path))
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		rel = filepath.ToSlash(rel)
		if name, ok := strings.CutPrefix(rel, fileDir(root, model)+"/"); ok && name != "" {
			return root + ":" + rel, true
		}
	}
	return "", false
}

// split returns the absolute path of a recorded file and its path below the
// staging directory of model.
func (s *Store) split(model, file string) (path, name string, ok bool) {
	root, rel, ok := strings.Cut(file, ":")
	dir := s.rootDir(root)
	if !ok || dir == "" || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", "", false
	}
	name, ok = strings.CutPrefix(rel, fileDir(root, model)+"/")
	if !ok {
		return "", "", false
	}
	return filepath.Join(dir, filepath.FromSlash(rel)), name, true
}

func (s *Store) record(model string) *record {
	r, ok := s.models[model]
	if !ok {
		r = &record{}
		s.models[model] = r
	}
	return r
}

func (r *record) add(file string) {
	if !slices.Contains(r.Files, file) {
		r.Files = append(r.Files, file)
	}
	r.Uses = slices.DeleteFunc(r.Uses, func(u string) bool { return u == file })
}

func (r *record) used(t time.Time) {
	if t.After(r.LastUsed) {
		r.LastUsed = t
	}
}

// saveLocked writes the whole record and empties the journal. The caller
// holds mu. It is for what happens once per listing or delete; a file of a
// transfer goes to the journal with noteLocked.
func (s *Store) saveLocked() {
	err := func() error {
		data, err := json.Marshal(s.models)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(s.o.StatePath), 0o750); err != nil {
			return err
		}
		tmp := s.o.StatePath + ".tmp"
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, s.o.StatePath); err != nil {
			return err
		}
		if err := os.Remove(s.journalPath()); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}()
	if err != nil {
		xlog.Warn("Could not save the record of staged models", "path", s.o.StatePath, "error", err)
	}
}

// Touch says that a frontend asks about a file of model, which it does before
// it decides whether to send it. It protects the model for the grace period.
// A file that is there is remembered as used by the model: the answer may make
// the frontend send nothing.
func (s *Store) Touch(model, path string) {
	file, ok := s.locate(model, path)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := journalEntry{Model: model, At: s.o.Now()}
	if _, exists := fileSize(path); exists {
		e.File, e.Use = file, true
	}
	s.noteLocked(e)
}

// Receive is called before the bytes of a file of model arrive at path, with
// the number of bytes the transfer adds to the disk and the size of all the
// files of the model (0 when unknown). It makes room and returns the function
// that ends the transfer.
//
// Room is made for the whole model before its first file, so nothing is
// deleted for a model that cannot fit. A limit that the operator set refuses
// the transfer with an error that contains workerctl.StagedStorageLimitText.
// The default free-space floor never does: the transfer goes ahead as it would
// without reclaim.
func (s *Store) Receive(ctx context.Context, model, path string, incoming, modelBytes int64) (func(ok bool), error) {
	file, ok := s.locate(model, path)
	if !ok {
		return func(bool) {}, nil
	}
	size, existed := fileSize(path)
	res := &reservation{path: path, want: size + max(incoming, 0)}

	s.mu.Lock()
	r := s.record(model)
	r.transfers++
	// A new file is recorded before its bytes arrive, so that a transfer that
	// stops halfway leaves nothing behind that reclaim cannot see. A file
	// that is there already is recorded when its new bytes have arrived.
	started := journalEntry{Model: model, At: s.o.Now()}
	if !existed {
		started.File = file
	}
	s.noteLocked(started)
	s.mu.Unlock()

	done := func(ok bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.reservations, res)
		r.transfers--
		ended := journalEntry{Model: model, At: s.o.Now()}
		if ok {
			ended.File = file
		}
		if e, found := s.expected[model]; found {
			e.until = s.o.Now().Add(expectFor)
			s.expected[model] = e
		}
		s.noteLocked(ended)
	}

	s.admit.Lock()
	defer s.admit.Unlock()
	if s.Settings().Enabled && incoming > 0 && !s.takeExpected(model, incoming) {
		need := incoming
		if modelBytes > 0 {
			need = max(modelBytes-s.present(model), incoming)
		}
		if err := s.makeRoom(ctx, need+s.pending(model)); err != nil {
			done(false)
			return nil, err
		}
		if need > incoming {
			s.mu.Lock()
			s.expected[model] = expectation{bytes: need - incoming, until: s.o.Now().Add(expectFor)}
			s.mu.Unlock()
		}
	}
	s.mu.Lock()
	s.reservations[res] = struct{}{}
	s.mu.Unlock()
	return done, nil
}

// takeExpected reports that room for incoming bytes of model was made when its
// first file was admitted, and takes them from that reservation.
func (s *Store) takeExpected(model string, incoming int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.expected[model]
	if !ok || e.bytes < incoming || s.o.Now().After(e.until) {
		delete(s.expected, model)
		return false
	}
	e.bytes -= incoming
	s.expected[model] = e
	return true
}

// present is what the staging directories of model hold already.
func (s *Store) present(model string) int64 {
	var n int64
	for _, dir := range s.roots() {
		root := rootModels
		if dir == s.o.CacheRoot {
			root = rootCache
		}
		_ = filepath.WalkDir(filepath.Join(dir, filepath.FromSlash(fileDir(root, model))), func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || strings.HasSuffix(path, ".sha256") || strings.HasSuffix(path, ".sha256.target") {
				return nil
			}
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
			return nil
		})
	}
	return n
}

// pending is the bytes that running transfers, and admitted models other than
// model, still have to write.
func (s *Store) pending(model string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for r := range s.reservations {
		size, _ := fileSize(r.path)
		n += max(r.want-size, 0)
	}
	for m, e := range s.expected {
		if s.o.Now().After(e.until) {
			delete(s.expected, m)
		} else if m != model {
			n += e.bytes
		}
	}
	return n
}

// over reports whether writing incoming bytes would break a limit.
func (s *Store) over(incoming int64, limits reclaim.Limits) bool {
	if limits.MaxSize > 0 {
		var used int64
		s.mu.Lock()
		seen := map[string]bool{}
		for model, r := range s.models {
			for _, file := range r.Files {
				if path, _, ok := s.split(model, file); ok && !seen[path] {
					seen[path] = true
					used += sizeWithSidecars(path)
				}
			}
		}
		s.mu.Unlock()
		if used+incoming > limits.MaxSize {
			return true
		}
	}
	if !limits.MinFree.IsSet() {
		return false
	}
	free, total, err := s.o.DiskUsage(s.DiskPath())
	if err != nil {
		xlog.Warn("Could not read the free disk space for a staged transfer", "path", s.DiskPath(), "error", err)
		return false
	}
	required := limits.MinFree.Required(total)
	return required > 0 && free-incoming < required
}

// makeRoom deletes staged models until need bytes fit the limits. It returns
// an error only for a limit the operator set; see Receive.
func (s *Store) makeRoom(ctx context.Context, need int64) error {
	st := s.Settings()
	_, limits, err := st.Resolve(reclaim.CategoryModels)
	if err != nil {
		xlog.Warn("The storage reclaim settings of the staged models are not valid", "error", err)
		return nil
	}
	if !s.over(need, limits) || s.Shared(ctx) {
		// In a shared directory the category does not run, so it limits
		// nothing.
		return nil
	}
	// The check may have brought new limits from the frontend.
	st = s.Settings()
	if _, limits, err = st.Resolve(reclaim.CategoryModels); err != nil || !st.Enabled {
		return nil
	}
	_, err = s.enf.Reclaim(ctx, reclaim.CategoryModels, need)
	if err == nil && !s.over(need, limits) {
		return nil
	}

	// The limits cannot all be kept. A floor that nobody set must not stop a
	// load that works without reclaim: free what the transfer itself needs.
	strictFloor := st.MinFree != "" && limits.MinFree.IsSet()
	_, err = s.enf.MakeRoom(ctx, reclaim.CategoryModels, need, func(l reclaim.Limits) reclaim.Limits {
		if s.Settings().MinFree == "" || !l.MinFree.IsSet() {
			l.MinFree = reclaim.MinFree{Bytes: 1}
		}
		return l
	})
	var limit *reclaim.StorageLimitError
	switch {
	case errors.As(err, &limit) && (limit.LimitKind == "max_size" || strictFloor):
		return fmt.Errorf("%s: %w", workerctl.StagedStorageLimitText, err)
	case (limits.MaxSize > 0 || strictFloor) && s.over(need, reclaim.Limits{MaxSize: limits.MaxSize, MinFree: strictOr(strictFloor, limits.MinFree)}):
		return fmt.Errorf("%s: %w", workerctl.StagedStorageLimitText,
			&reclaim.StorageLimitError{Category: reclaim.CategoryModels, Needed: need, LimitKind: "free_space_after_reclaim"})
	}
	if s.over(need, limits) {
		xlog.Warn("The free space floor of the staged models cannot be kept; the transfer goes ahead", "path", s.DiskPath(), "bytes", need, "error", err)
	}
	return nil
}

func strictOr(strict bool, m reclaim.MinFree) reclaim.MinFree {
	if strict {
		return m
	}
	return reclaim.MinFree{}
}

func (s *Store) presenceName() string {
	return presencePrefix + strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == os.PathSeparator {
			return '_'
		}
		return r
	}, s.o.NodeID) + workerctl.MarkerSuffix
}

func (s *Store) presenceNeeded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.noPresence
}

// Announce writes the presence file of this worker into its directories.
func (s *Store) Announce() {
	if !s.presenceNeeded() {
		return
	}
	for _, dir := range s.roots() {
		path := filepath.Join(dir, s.presenceName())
		if _, err := s.o.Stamp(path); err != nil {
			xlog.Debug("Could not write the presence file of the worker", "path", path, "error", err)
		}
	}
}

func (s *Store) withdraw() {
	for _, dir := range s.roots() {
		_ = os.Remove(filepath.Join(dir, s.presenceName()))
	}
}

// otherWorker refreshes the presence file of this worker and looks for the one
// of another. Ages are compared between the times the file system gave the two
// files, so the clocks of the hosts do not matter. Files of someone else that
// are long stale are removed.
func (s *Store) otherWorker() block {
	if !s.presenceNeeded() {
		return block{workerctl.BlockedShared, "the cluster runs in shared-models mode"}
	}
	var out block
	for _, dir := range s.roots() {
		now, stampErr := s.o.Stamp(filepath.Join(dir, s.presenceName()))
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return block{workerctl.BlockedUnverified, "the directory cannot be listed: " + err.Error()}
		}
		for _, e := range entries {
			presence := strings.HasPrefix(e.Name(), presencePrefix)
			if (!presence && !strings.HasPrefix(e.Name(), workerctl.SharedProbePrefix)) || e.Name() == s.presenceName() {
				continue
			}
			path := filepath.Join(dir, e.Name())
			info, err := e.Info()
			if err != nil {
				continue
			}
			switch {
			case stampErr != nil && presence:
				out = block{workerctl.BlockedShared, "another worker uses it: " + path}
			case stampErr != nil:
			case now.Sub(info.ModTime()) > staleAfter:
				_ = os.Remove(path)
			case presence && now.Sub(info.ModTime()) < presenceFresh:
				out = block{workerctl.BlockedShared, "another worker uses it: " + path}
			}
		}
		if stampErr != nil && out.code == "" {
			out = block{workerctl.BlockedUnverified, "the presence file cannot be written: " + stampErr.Error()}
		}
	}
	return out
}

// ask queries the frontend about the records. With probe set it also writes
// probe files that a frontend which shares a directory finds; probeErr says
// that one could not be written, so the answer proves nothing about sharing.
func (s *Store) ask(ctx context.Context, only string, probe bool) (answer *workerctl.StagedModelsAnswer, probeErr, err error) {
	if s.o.Query == nil {
		return nil, nil, errors.New("no frontend to ask")
	}
	var q workerctl.StagedModelsQuery
	dirs := map[string]bool{}
	for _, dir := range s.roots() {
		dirs[dir] = true
	}
	s.mu.Lock()
	for model, r := range s.models {
		if (only != "" && model != only) || len(r.Files) == 0 {
			continue
		}
		e := workerctl.StagedModelsEntry{Model: model}
		for _, file := range r.Files {
			if _, name, ok := s.split(model, file); ok {
				e.Files = append(e.Files, name)
				root, _, _ := strings.Cut(file, ":")
				dirs[filepath.Join(s.rootDir(root), filepath.FromSlash(fileDir(root, model)))] = true
			}
		}
		q.Models = append(q.Models, e)
	}
	s.mu.Unlock()

	if probe {
		var nonce [12]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return nil, nil, err
		}
		name := workerctl.SharedProbePrefix + hex.EncodeToString(nonce[:]) + workerctl.MarkerSuffix
		for dir := range dirs {
			path := filepath.Join(dir, name)
			err := os.WriteFile(path, nil, 0o600)
			switch {
			case err == nil:
				defer func() { _ = os.Remove(path) }()
			case !errors.Is(err, fs.ErrNotExist):
				// A directory that does not exist holds nothing to share.
				probeErr = err
			}
		}
		q.Probe = []string{name}
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	answer, err = s.o.Query(ctx, q)
	if err != nil {
		return nil, probeErr, err
	}
	s.mu.Lock()
	s.noPresence = answer.SharedByConfig
	s.mu.Unlock()
	if answer.SharedByConfig {
		s.withdraw()
	}
	return answer, probeErr, nil
}

func blockOf(a *workerctl.StagedModelsAnswer) block {
	switch {
	case a.SharedByConfig || a.SharedModels:
		return block{workerctl.BlockedShared, "the frontend reports shared models (LOCALAI_DISTRIBUTED_SHARED_MODELS, or it sees the files of this worker)"}
	case a.OlderWorkers:
		return block{workerctl.BlockedOlderWorkers, "a backend node of an older version is registered, and it could share the directory"}
	case a.ProbeIncomplete:
		return block{workerctl.BlockedUnverified, "the frontend could not look through its whole models directory"}
	}
	return block{}
}

func (s *Store) setBlocked(b block) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b.code != "" && s.blocked.code != b.code {
		xlog.Error("Storage reclaim of staged models is not available: the models directory of this worker is shared, or may be. Nothing is deleted",
			"why", b.why, "models_path", s.o.ModelsRoot)
	}
	if b.code == "" && s.blocked.code != "" {
		xlog.Info("The models directory of this worker is no longer shared; storage reclaim of staged models applies again")
	}
	s.blocked = b
	if b.code != "" {
		s.reclaimable = 0
	}
}

// Blocked says why nothing is deleted, as of the last check: a
// workerctl.Blocked code and the reason in words, both empty when not blocked.
func (s *Store) Blocked() (code, why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.blocked.code, s.blocked.why
}

// check asks the frontend with probe files and records whether the directory
// may be shared: another worker announces itself in it, the frontend finds a
// probe file or runs in shared-models mode, an older worker could be in it, or
// none of that could be verified. A frontend that does not answer gives no
// verdict here; nothing is deleted without an answer anyway.
func (s *Store) check(ctx context.Context) (*workerctl.StagedModelsAnswer, error) {
	local := s.otherWorker()
	answer, probeErr, err := s.ask(ctx, "", true)
	var b block
	switch {
	case local.code != "":
		b = local
	case err != nil:
		return nil, err
	case blockOf(answer).code != "":
		b = blockOf(answer)
	case probeErr != nil:
		b = block{workerctl.BlockedUnverified, "a probe file cannot be written: " + probeErr.Error()}
	}
	s.setBlocked(b)
	return answer, err
}

// Shared checks whether this worker shares, or may share, a directory.
func (s *Store) Shared(ctx context.Context) bool {
	_, _ = s.check(ctx)
	code, _ := s.Blocked()
	return code != ""
}

// applyUseLocked records the last inference use the frontend reported.
func (s *Store) applyUseLocked(a *workerctl.StagedModelsAnswer) {
	now := s.o.Now()
	for model, st := range a.Models {
		if r, ok := s.models[model]; ok && st.IdleSeconds != nil {
			r.used(now.Add(-time.Duration(max(*st.IdleSeconds, 0)) * time.Second))
		}
	}
}

// protectedLocked says why a model must not be deleted now, or returns "".
func (s *Store) protectedLocked(model string, r *record, st workerctl.StagedModelStatus, known bool) string {
	switch {
	case r.transfers > 0:
		return workerctl.ProtectedTransferring
	case s.o.Now().Sub(r.StagedAt) < s.o.Grace:
		return workerctl.ProtectedRecent
	case s.o.Busy == nil || s.o.Busy(model):
		return workerctl.ProtectedInUse
	case !known:
		return workerctl.ProtectedUnknown
	case st.Pinned:
		return workerctl.ProtectedPinned
	case st.Active:
		return workerctl.ProtectedReplica
	case s.blocked.code != "":
		return workerctl.ProtectedBlocked
	}
	return ""
}

// ownersLocked counts the models that hold or use each path.
func (s *Store) ownersLocked() map[string]int {
	owners := map[string]int{}
	for model, r := range s.models {
		for _, file := range slices.Concat(r.Files, r.Uses) {
			if path, _, ok := s.split(model, file); ok {
				owners[path]++
			}
		}
	}
	return owners
}

// pruneLocked forgets files that are gone, such as after model.delete.
func (s *Store) pruneLocked() {
	for model, r := range s.models {
		if r.transfers > 0 {
			continue
		}
		gone := func(file string) bool {
			path, _, ok := s.split(model, file)
			if !ok {
				return true
			}
			_, err := os.Lstat(path)
			return errors.Is(err, fs.ErrNotExist)
		}
		r.Files = slices.DeleteFunc(r.Files, gone)
		r.Uses = slices.DeleteFunc(r.Uses, gone)
		if len(r.Files) == 0 && len(r.Uses) == 0 && s.o.Now().Sub(r.StagedAt) >= s.o.Grace {
			delete(s.models, model)
		}
	}
}

// itemsLocked builds the reclaim items from an answer, which may be nil, and
// the view of them that the API shows.
func (s *Store) itemsLocked(answer *workerctl.StagedModelsAnswer) ([]reclaim.Item, []workerctl.StagedModelInfo) {
	owners := s.ownersLocked()
	var items []reclaim.Item
	var infos []workerctl.StagedModelInfo
	var reclaimable int64
	for model, r := range s.models {
		if len(r.Files) == 0 {
			continue
		}
		var st workerctl.StagedModelStatus
		known := false
		if answer != nil {
			st, known = answer.Models[model]
		}
		why := s.protectedLocked(model, r, st, known)
		// Without an answer the frontend is not known to lack the model:
		// nothing may be deleted, which is a different thing to say.
		if answer == nil && why == workerctl.ProtectedUnknown {
			why = workerctl.ProtectedBlocked
		}
		it := reclaim.Item{ID: model, LastUsed: r.LastUsed, Protected: why != "", ProtectedReason: why}
		if it.LastUsed.IsZero() {
			it.LastUsed = s.o.Now()
		}
		var total int64
		for _, file := range r.Files {
			path, name, ok := s.split(model, file)
			if !ok {
				continue
			}
			size := sizeWithSidecars(path)
			total += size
			// Bytes that deleting this model does not free still count in the
			// space the category uses.
			if owners[path] > 1 || (known && !slices.Contains(st.Restageable, name)) || !s.contained(file, path) {
				it.Shared = append(it.Shared, reclaim.SharedPart{Key: path, Size: size})
				continue
			}
			it.Size += size
		}
		info := workerctl.StagedModelInfo{ID: model, SizeBytes: total, LastUsed: it.LastUsed, Protected: why}
		if !it.Protected {
			reclaimable += it.Size
			info.ReclaimableBytes = it.Size
			if it.Size == 0 {
				info.Protected = workerctl.ProtectedNoResend
			}
		}
		items = append(items, it)
		infos = append(infos, info)
	}
	if !s.Settings().Enabled {
		reclaimable = 0
	}
	s.reclaimable = reclaimable
	return items, infos
}

// list reads the staged models now, with a check for a shared directory.
func (s *Store) list(ctx context.Context) ([]reclaim.Item, []workerctl.StagedModelInfo) {
	gen := s.gen.Load()
	answer, err := s.check(ctx)
	if err != nil {
		xlog.Warn("Storage reclaim of staged models: the frontend did not answer, so nothing is deleted", "error", err)
		answer = nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	if answer != nil {
		s.applyUseLocked(answer)
	}
	s.saveLocked()
	items, infos := s.itemsLocked(answer)
	slices.SortFunc(infos, func(a, b workerctl.StagedModelInfo) int {
		if c := a.LastUsed.Compare(b.LastUsed); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	for i := range items {
		items[i].Listing = gen
	}
	s.listed, s.listErr = infos, err
	return items, infos
}

// Items lists the staged models with the size each one frees.
func (s *Store) Items(ctx context.Context) ([]reclaim.Item, error) {
	items, _ := s.list(ctx)
	return items, nil
}

// Listed is what the last listing found: the staged models, least recently
// used first, with the reason each protected one is kept, and the error when
// the frontend did not answer.
func (s *Store) Listed() ([]workerctl.StagedModelInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.listed), s.listErr
}

// Refresh records the last use the frontend knows and recomputes what could
// be freed.
func (s *Store) Refresh(ctx context.Context) error {
	answer, _, err := s.ask(ctx, "", false)
	if err == nil && blockOf(answer).code != "" {
		s.setBlocked(blockOf(answer))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.reclaimable = 0
		return err
	}
	s.pruneLocked()
	s.applyUseLocked(answer)
	s.saveLocked()
	s.itemsLocked(answer)
	return nil
}

// Reclaimable is the bytes that reclaim could free now, as of the last check.
// It is 0 when the category is off.
func (s *Store) Reclaimable() int64 {
	if !s.Settings().Enabled {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reclaimable
}

// contained reports that path really lies in its root: a directory link in
// the staging tree may lead to files that other things use.
func (s *Store) contained(file, path string) bool {
	root, _, _ := strings.Cut(file, ":")
	dir, err := filepath.EvalSymlinks(s.rootDir(root))
	if err != nil {
		return false
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, parent)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// Delete removes the files of one staged model that the frontend can send
// again. It checks every protection again, and holds mu while it removes, so
// a load that asks about a file afterwards is told it is gone.
func (s *Store) Delete(ctx context.Context, item reclaim.Item) error {
	answer, _, err := s.ask(ctx, item.ID, false)
	if err != nil {
		return fmt.Errorf("model %q: the frontend did not answer: %w", item.ID, reclaim.ErrSkipped)
	}
	if b := blockOf(answer); b.code != "" {
		s.setBlocked(b)
	}
	other := s.otherWorker()

	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.models[item.ID]
	if !ok {
		return nil
	}
	st, known := answer.Models[item.ID]
	why := s.protectedLocked(item.ID, r, st, known)
	switch {
	case why != "":
	case other.code != "":
		why = workerctl.ProtectedBlocked
	case !s.Settings().Enabled || s.gen.Load() != item.Listing:
		// The plan was made with other settings.
		why = "the settings changed"
	}
	if why != "" {
		return fmt.Errorf("model %q is protected (%s): %w", item.ID, why, reclaim.ErrSkipped)
	}

	owners := s.ownersLocked()
	var errs []error
	var left []string
	for _, file := range r.Files {
		path, name, ok := s.split(item.ID, file)
		if !ok {
			continue
		}
		if owners[path] > 1 || !slices.Contains(st.Restageable, name) || !s.contained(file, path) {
			left = append(left, file)
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			left = append(left, file)
			continue
		}
		for _, suffix := range sidecars {
			if err := os.Remove(path + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		root, rel, _ := strings.Cut(file, ":")
		if root == rootCache {
			storage.ForgetCacheSHA256(s.o.CacheRoot, rel)
		}
		removeEmptyDirs(filepath.Dir(path), s.rootDir(root))
	}
	if len(left) == 0 {
		delete(s.models, item.ID)
	} else {
		r.Files = left
	}
	s.saveLocked()
	return errors.Join(errs...)
}

// Start keeps the presence file fresh, records the last use and runs the
// background check. All of it runs with the category off too, because a
// frontend can switch it on. It returns the function that stops all of it.
func (s *Store) Start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.Announce()
	s.enf.Start(ctx)
	go func() {
		defer close(done)
		var checked time.Time
		failing := false
		tick := time.NewTicker(refreshEvery)
		defer tick.Stop()
		for {
			code, _ := s.Blocked()
			interval := max(s.o.Interval, refreshEvery)
			var err error
			if s.Settings().Enabled && (code != "" || time.Since(checked) >= interval) {
				checked = time.Now()
				_, err = s.check(ctx)
			}
			if err == nil {
				err = s.Refresh(ctx)
			}
			// Once per outage: an older frontend never answers.
			if err != nil && ctx.Err() == nil && !failing {
				xlog.Warn("Storage reclaim of staged models: could not ask the frontend, so nothing is deleted", "error", err)
			}
			failing = err != nil
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				s.Announce()
			}
		}
	}()
	return func() {
		cancel()
		<-done
		s.enf.Stop()
		s.mu.Lock()
		s.saveLocked()
		s.mu.Unlock()
		s.withdraw()
	}
}

func fileSize(path string) (int64, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, err == nil
	}
	return info.Size(), true
}

func sizeWithSidecars(path string) int64 {
	n, _ := fileSize(path)
	for _, suffix := range sidecars {
		m, _ := fileSize(path + suffix)
		n += m
	}
	return n
}

// removeEmptyDirs removes dir and its parents below root while they are empty.
func removeEmptyDirs(dir, root string) {
	for dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}
