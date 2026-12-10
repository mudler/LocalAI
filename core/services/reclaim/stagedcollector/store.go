// SPDX-License-Identifier: MIT

// Package stagedcollector is the storage reclaim of the models that a
// frontend staged to a distributed worker. The unit is one staged model with
// all its files, and the least recently used one goes first.
//
// The store records only files whose bytes the worker received from a
// frontend. A file that the worker or a backend downloaded or created, and a
// file that the frontend only asked about, is never recorded, so it is never
// deleted. That also covers a shared models directory: the frontend sends
// nothing there. Before a delete the store still checks for a shared
// directory, see Shared.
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
	// markerSuffix is one that the model listing of every frontend version
	// skips, so that a marker in a shared directory never shows as a model.
	markerSuffix = ".keep"
	// presenceFresh is how long the presence file of another worker counts.
	presenceFresh = 10 * time.Minute
	// refreshEvery is how often the store asks the frontend for the last use.
	// A replica that is unloaded leaves no record behind, so this is also the
	// precision of the last use.
	refreshEvery = time.Minute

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
	// Settings are the limits as the operator wrote them.
	Settings reclaim.Settings
	// Interval is the time between two background checks.
	Interval time.Duration
	// Grace protects a model whose files were received or asked about that
	// short ago. Zero is reclaim.DefaultGracePeriod.
	Grace time.Duration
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
	// Files are "<root>:<path below the root>".
	Files []string `json:"files"`

	transfers int
}

type reservation struct {
	path string
	want int64
}

// Store records the staged models of a worker and reclaims them. It is the
// reclaim.Collector of the models category.
type Store struct {
	o   Options
	enf *reclaim.Enforcer

	// admit makes the check and the reservation of a transfer one step.
	admit sync.Mutex

	// mu guards what follows. It is held during a delete, so that a transfer
	// that asks about a file sees it either before or after the delete.
	mu           sync.Mutex
	models       map[string]*record
	reservations map[*reservation]struct{}
	shared       string // why the directory is shared, empty when it is not
	reclaimable  int64
}

var _ reclaim.Collector = (*Store)(nil)

type source struct{ o *Options }

func (s source) Interval() time.Duration { return s.o.Interval }

func (s source) Settings(c reclaim.Category) reclaim.Settings {
	if c == reclaim.CategoryModels {
		return s.o.Settings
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
	s := &Store{o: o, models: map[string]*record{}, reservations: map[*reservation]struct{}{}}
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
	s.enf = reclaim.NewEnforcer(source{o: &s.o}, reclaim.WithClock(o.Now), reclaim.WithDiskStat(o.DiskUsage))
	s.enf.Register(s)
	return s, nil
}

// Enforcer is the enforcer of the models category over this store.
func (s *Store) Enforcer() *reclaim.Enforcer { return s.enf }

// Category is reclaim.CategoryModels.
func (s *Store) Category() reclaim.Category { return reclaim.CategoryModels }

// DiskPath is the directory the transfers of this worker write to.
func (s *Store) DiskPath() string {
	if s.o.CacheRoot != "" {
		return s.o.CacheRoot
	}
	return s.o.ModelsRoot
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
}

func (r *record) used(t time.Time) {
	if t.After(r.LastUsed) {
		r.LastUsed = t
	}
}

// saveLocked writes the record. The caller holds mu.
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
		return os.Rename(tmp, s.o.StatePath)
	}()
	if err != nil {
		xlog.Warn("Could not save the record of staged models", "path", s.o.StatePath, "error", err)
	}
}

// Touch says that a frontend asks about a file of model, which it does before
// it decides whether to send it. It protects the model for the grace period.
// It records no file: the answer may make the frontend send nothing.
func (s *Store) Touch(model, path string) {
	if _, ok := s.locate(model, path); !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.record(model)
	r.StagedAt = s.o.Now()
	r.used(r.StagedAt)
	s.saveLocked()
}

// Receive is called before the bytes of a file of model arrive at path, with
// the number of bytes the transfer adds to the disk. It makes room for them
// and returns the function that ends the transfer. When they cannot fit
// without deleting a protected file, it returns an error that contains
// workerctl.StagedStorageLimitText.
func (s *Store) Receive(ctx context.Context, model, path string, incoming int64) (func(ok bool), error) {
	file, ok := s.locate(model, path)
	if !ok {
		return func(bool) {}, nil
	}
	size, existed := fileSize(path)
	res := &reservation{path: path, want: size + max(incoming, 0)}

	s.mu.Lock()
	r := s.record(model)
	r.transfers++
	r.StagedAt = s.o.Now()
	r.used(r.StagedAt)
	// A new file is recorded before its bytes arrive, so that a transfer that
	// stops halfway leaves nothing behind that reclaim cannot see. A file
	// that is there already is recorded when its new bytes have arrived.
	if !existed {
		r.add(file)
	}
	s.saveLocked()
	s.mu.Unlock()

	done := func(ok bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.reservations, res)
		r.transfers--
		r.StagedAt = s.o.Now()
		r.used(r.StagedAt)
		if ok {
			r.add(file)
		}
		s.saveLocked()
	}

	s.admit.Lock()
	defer s.admit.Unlock()
	if s.o.Settings.Enabled && incoming > 0 {
		if err := s.makeRoom(ctx, incoming); err != nil {
			done(false)
			return nil, err
		}
	}
	s.mu.Lock()
	s.reservations[res] = struct{}{}
	s.mu.Unlock()
	return done, nil
}

// pending is the bytes that running transfers still have to write.
func (s *Store) pending() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for r := range s.reservations {
		size, _ := fileSize(r.path)
		n += max(r.want-size, 0)
	}
	return n
}

// over reports whether writing incoming bytes would break a limit.
func (s *Store) over(incoming int64) bool {
	_, limits, err := s.o.Settings.Resolve(reclaim.CategoryModels)
	if err != nil {
		return false
	}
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

func (s *Store) makeRoom(ctx context.Context, incoming int64) error {
	need := incoming + s.pending()
	if !s.over(need) || s.Shared(ctx) {
		// In a shared directory the category does not run, so it limits
		// nothing.
		return nil
	}
	_, err := s.enf.Reclaim(ctx, reclaim.CategoryModels, need)
	var limit *reclaim.StorageLimitError
	if errors.As(err, &limit) {
		return fmt.Errorf("%s: %w", workerctl.StagedStorageLimitText, err)
	}
	if err != nil {
		xlog.Warn("Storage reclaim before a staged transfer did not complete", "error", err)
	}
	if s.over(need) {
		return fmt.Errorf("%s: %w", workerctl.StagedStorageLimitText,
			&reclaim.StorageLimitError{Category: reclaim.CategoryModels, Needed: need, LimitKind: "free_space_after_reclaim"})
	}
	return nil
}

// Announce writes the presence file of this worker into its directories.
func (s *Store) Announce() {
	now := time.Now()
	for _, dir := range []string{s.o.ModelsRoot, s.o.CacheRoot} {
		if dir == "" {
			continue
		}
		path := filepath.Join(dir, s.presenceName())
		err := os.Chtimes(path, now, now)
		if errors.Is(err, fs.ErrNotExist) {
			err = os.WriteFile(path, nil, 0o600)
		}
		if err != nil {
			// A directory that does not exist or is read-only holds nothing
			// this worker could delete.
			xlog.Debug("Could not write the presence file of the worker", "path", path, "error", err)
		}
	}
}

func (s *Store) presenceName() string {
	return presencePrefix + strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == os.PathSeparator {
			return '_'
		}
		return r
	}, s.o.NodeID) + markerSuffix
}

// otherWorker returns the presence file of another worker that is active in a
// directory of this one, or "".
func (s *Store) otherWorker() string {
	s.Announce()
	for _, dir := range []string{s.o.ModelsRoot, s.o.CacheRoot} {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), presencePrefix) || e.Name() == s.presenceName() {
				continue
			}
			info, err := e.Info()
			if err == nil && time.Since(info.ModTime()) < presenceFresh {
				return filepath.Join(dir, e.Name())
			}
		}
	}
	return ""
}

// ask queries the frontend about the records. With probe set it also writes
// probe files that a frontend which shares a directory finds.
func (s *Store) ask(ctx context.Context, only string, probe bool) (*workerctl.StagedModelsAnswer, error) {
	if s.o.Query == nil {
		return nil, errors.New("no frontend to ask")
	}
	var q workerctl.StagedModelsQuery
	dirs := map[string]bool{s.o.ModelsRoot: true}
	if s.o.CacheRoot != "" {
		dirs[s.o.CacheRoot] = true
	}
	s.mu.Lock()
	for model, r := range s.models {
		if only != "" && model != only {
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
			return nil, err
		}
		name := workerctl.SharedProbePrefix + hex.EncodeToString(nonce[:]) + markerSuffix
		for dir := range dirs {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, nil, 0o600); err == nil {
				defer func() { _ = os.Remove(path) }()
			}
		}
		q.Probe = []string{name}
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return s.o.Query(ctx, q)
}

func (s *Store) setShared(why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if why != "" && s.shared == "" {
		xlog.Error("Storage reclaim of staged models is not available: the models directory of this worker is shared. Nothing is deleted",
			"why", why, "models_path", s.o.ModelsRoot)
	}
	if why == "" && s.shared != "" {
		xlog.Info("The models directory of this worker is no longer shared; storage reclaim of staged models applies again")
	}
	s.shared = why
	if why != "" {
		s.reclaimable = 0
	}
}

// Shared checks whether this worker shares a directory with the frontend or
// with another worker. It is shared when the frontend runs in shared-models
// mode, when the frontend finds a probe file the worker wrote, or when another
// worker announces itself in the directory. A frontend that does not answer
// gives no verdict here; nothing is deleted without an answer anyway.
func (s *Store) Shared(ctx context.Context) bool {
	if other := s.otherWorker(); other != "" {
		s.setShared("another worker uses it: " + other)
		return true
	}
	answer, err := s.ask(ctx, "", true)
	if err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.shared != ""
	}
	s.applyShared(answer)
	return answer.SharedModels
}

func (s *Store) applyShared(a *workerctl.StagedModelsAnswer) {
	if a.SharedModels {
		s.setShared("the frontend reports shared models (LOCALAI_DISTRIBUTED_SHARED_MODELS, or it sees the files of this worker)")
		return
	}
	s.setShared("")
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
		return "being transferred"
	case s.o.Now().Sub(r.StagedAt) < s.o.Grace:
		return "staged or asked about a moment ago"
	case s.o.Busy == nil || s.o.Busy(model):
		return "loaded, loading or serving"
	case !known:
		return "unknown to the frontend, or the frontend did not answer"
	case st.Pinned:
		return "pinned"
	case st.Active:
		return "a replica on this worker"
	case s.shared != "":
		return "in a shared directory"
	}
	return ""
}

// owners counts the models that record each path.
func (s *Store) ownersLocked() map[string]int {
	owners := map[string]int{}
	for model, r := range s.models {
		for _, file := range r.Files {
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
		r.Files = slices.DeleteFunc(r.Files, func(file string) bool {
			path, _, ok := s.split(model, file)
			if !ok {
				return true
			}
			_, err := os.Lstat(path)
			return errors.Is(err, fs.ErrNotExist)
		})
		if len(r.Files) == 0 && s.o.Now().Sub(r.StagedAt) >= s.o.Grace {
			delete(s.models, model)
		}
	}
}

// items builds the reclaim items from an answer, which may be nil.
func (s *Store) itemsLocked(answer *workerctl.StagedModelsAnswer) []reclaim.Item {
	owners := s.ownersLocked()
	var items []reclaim.Item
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
		it := reclaim.Item{ID: model, LastUsed: r.LastUsed, Protected: s.protectedLocked(model, r, st, known) != ""}
		if it.LastUsed.IsZero() {
			it.LastUsed = s.o.Now()
		}
		for _, file := range r.Files {
			path, name, ok := s.split(model, file)
			if !ok {
				continue
			}
			size := sizeWithSidecars(path)
			// Bytes that deleting this model does not free still count in the
			// space the category uses.
			if owners[path] > 1 || (known && !slices.Contains(st.Restageable, name)) || !s.contained(file, path) {
				it.Shared = append(it.Shared, reclaim.SharedPart{Key: path, Size: size})
				continue
			}
			it.Size += size
		}
		if !it.Protected {
			reclaimable += it.Size
		}
		items = append(items, it)
	}
	s.reclaimable = reclaimable
	return items
}

// Items lists the staged models with the size each one frees.
func (s *Store) Items(ctx context.Context) ([]reclaim.Item, error) {
	other := s.otherWorker()
	answer, err := s.ask(ctx, "", true)
	if err != nil {
		xlog.Warn("Storage reclaim of staged models: the frontend did not answer, so nothing is deleted", "error", err)
		answer = nil
	}
	switch {
	case other != "":
		s.setShared("another worker uses it: " + other)
	case answer != nil:
		s.applyShared(answer)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	if answer != nil {
		s.applyUseLocked(answer)
	}
	s.saveLocked()
	return s.itemsLocked(answer), nil
}

// Refresh records the last use the frontend knows and recomputes what could
// be freed.
func (s *Store) Refresh(ctx context.Context) error {
	answer, err := s.ask(ctx, "", false)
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
	if !s.o.Settings.Enabled {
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
	answer, err := s.ask(ctx, item.ID, false)
	if err != nil {
		return fmt.Errorf("model %q: the frontend did not answer: %w", item.ID, reclaim.ErrSkipped)
	}
	if answer.SharedModels {
		s.applyShared(answer)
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
	if why == "" && (other != "" || answer.SharedModels) {
		why = "in a shared directory"
	}
	if why != "" {
		return fmt.Errorf("model %q is %s: %w", item.ID, why, reclaim.ErrSkipped)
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

// Start keeps the presence file fresh and, when the category is on, records
// the last use and runs the background check. The check does not start while
// the directory is shared. It returns the function that stops all of it.
func (s *Store) Start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.Announce()
	go func() {
		defer close(done)
		started := false
		tick := time.NewTicker(refreshEvery)
		defer tick.Stop()
		for {
			if s.o.Settings.Enabled {
				if !started && !s.Shared(ctx) {
					s.enf.Start(ctx)
					started = true
					xlog.Info("Storage reclaim of staged models started", "dir", s.DiskPath())
				}
				if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
					xlog.Warn("Storage reclaim of staged models: could not ask the frontend", "error", err)
				}
			}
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
