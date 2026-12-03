package clustersettings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/syncstate"
	"github.com/mudler/xlog"
)

const (
	// MapName is the syncstate subject namespace of the memory settings.
	MapName = "settings.memory"
	// MemoryKey is the key of the memory settings document.
	MemoryKey = "memory"
	// RuntimeKey is the key of the document of the other cluster-wide
	// runtime settings (config.ClusterSettingKeys): API keys, chat policy,
	// galleries, branding text and the rest. It travels on the same map and
	// table as the memory document, with its own revision. A frontend of an
	// older version ignores it.
	RuntimeKey = "runtime"

	// DefaultResync is how often a frontend re-reads the store, to repair a
	// missed delta.
	DefaultResync = 30 * time.Second

	// maxCASAttempts bounds the read-merge-write retries of one update.
	maxCASAttempts = 20
)

// Options configures a Service.
type Options struct {
	// Bus replicates changes to the other frontends. Nil: this frontend only.
	Bus messaging.Broadcaster
	// Store is the durable source of truth. Nil: in memory only.
	Store *DBStore
	// Apply puts a memory settings document into effect on this frontend
	// (the local ApplicationConfig and the services that read it). It is
	// called once per new revision, never concurrently.
	Apply func(config.RuntimeSettings)
	// ApplyRuntime does the same for the runtime settings document.
	ApplyRuntime func(config.RuntimeSettings)
	// Resync is the period of the store re-read; 0 uses DefaultResync.
	Resync time.Duration
}

// Service holds the cluster memory settings of one frontend.
type Service struct {
	opts Options
	m    *syncstate.SyncedMap[string, Entry]

	writeMu sync.Mutex // one local read-merge-write at a time

	applyMu sync.Mutex // serialises Apply and guards current
	current map[string]Entry

	stop chan struct{}
	done chan struct{}
}

// New builds the service, hydrates it from the store and applies the stored
// document. Seed it next with the frontend's env values.
func New(ctx context.Context, opts Options) (*Service, error) {
	if opts.Resync <= 0 {
		opts.Resync = DefaultResync
	}
	s := &Service{opts: opts, current: map[string]Entry{}, stop: make(chan struct{}), done: make(chan struct{})}
	cfg := syncstate.Config[string, Entry]{
		Name:    MapName,
		Key:     func(e Entry) string { return e.Key },
		Nats:    opts.Bus,
		OnApply: func(op string, _ string, e Entry) { s.applyEntry(e) },
	}
	if opts.Store != nil {
		cfg.Store = opts.Store
		cfg.Reconcile = opts.Resync
	}
	s.m = syncstate.New(cfg)
	if err := s.m.Start(ctx); err != nil {
		return nil, fmt.Errorf("clustersettings: starting: %w", err)
	}
	for _, key := range documents {
		if e, ok := s.m.Get(key); ok {
			s.applyEntry(e)
		}
	}
	// A hydrate after a reconnect fires no OnApply. This callback runs after
	// the map's own (registration order), so the map is fresh.
	if r, ok := opts.Bus.(interface{ OnReconnect(func()) }); ok {
		r.OnReconnect(func() {
			if err := s.Resync(context.Background()); err != nil {
				xlog.Warn("clustersettings: resync after reconnect failed", "error", err)
			}
		})
	}
	go s.resyncLoop()
	return s, nil
}

// Close stops the service.
func (s *Service) Close() error {
	select {
	case <-s.stop:
		return nil
	default:
	}
	close(s.stop)
	<-s.done
	return s.m.Close()
}

func (s *Service) resyncLoop() {
	defer close(s.done)
	t := time.NewTicker(s.opts.Resync)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			if err := s.Resync(context.Background()); err != nil {
				xlog.Warn("clustersettings: resync failed", "error", err)
			}
		}
	}
}

// documents are the keys of the settings documents, in apply order.
var documents = []string{MemoryKey, RuntimeKey}

// filter keeps the settings that belong in the document key.
func filter(key string, rs config.RuntimeSettings) config.RuntimeSettings {
	switch key {
	case MemoryKey:
		mem, _ := config.SplitMemorySettings(rs)
		return mem
	case RuntimeKey:
		cl, _ := config.SplitClusterSettings(rs)
		return cl
	}
	return config.RuntimeSettings{}
}

// Resync applies the newest stored documents when this frontend missed them.
func (s *Service) Resync(ctx context.Context) error {
	for _, key := range documents {
		e, ok, err := s.read(ctx, key)
		if err != nil {
			return err
		}
		if ok {
			s.applyEntry(e)
		}
	}
	return nil
}

func decode(e Entry) (config.RuntimeSettings, error) {
	var rs config.RuntimeSettings
	if e.Value == "" {
		return rs, nil
	}
	if err := json.Unmarshal([]byte(e.Value), &rs); err != nil {
		return rs, err
	}
	return filter(e.Key, rs), nil
}

// applyEntry puts e into effect when it is newer than what this frontend
// runs. Deltas can arrive out of order or twice; the revision orders them.
func (s *Service) applyEntry(e Entry) {
	var apply func(config.RuntimeSettings)
	switch e.Key {
	case MemoryKey:
		apply = s.opts.Apply
	case RuntimeKey:
		apply = s.opts.ApplyRuntime
	default:
		return
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if e.Revision <= s.current[e.Key].Revision {
		return
	}
	rs, err := decode(e)
	if err != nil {
		xlog.Warn("clustersettings: ignoring an unreadable settings document", "document", e.Key, "revision", e.Revision, "error", err)
		return
	}
	s.current[e.Key] = e
	if apply != nil {
		apply(rs)
	}
}

// Reapply puts the stored document of key (MemoryKey or RuntimeKey) into
// effect again, through Apply or ApplyRuntime: the empty document when none
// is stored. It runs in order with the documents that arrive over the bus,
// so a newer document is never followed by an older one.
func (s *Service) Reapply(key string) {
	apply := s.opts.Apply
	if key == RuntimeKey {
		apply = s.opts.ApplyRuntime
	}
	if apply == nil {
		return
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	var rs config.RuntimeSettings
	if e := s.current[key]; e.Revision > 0 {
		var err error
		if rs, err = decode(e); err != nil {
			xlog.Warn("clustersettings: ignoring an unreadable settings document", "document", key, "revision", e.Revision, "error", err)
			return
		}
	}
	apply(rs)
}

// Memory returns the memory settings in force and their revision (0 when
// none is stored).
func (s *Service) Memory() (config.RuntimeSettings, int64) { return s.document(MemoryKey) }

// Runtime returns the cluster-wide runtime settings in force and their
// revision (0 when none is stored).
func (s *Service) Runtime() (config.RuntimeSettings, int64) { return s.document(RuntimeKey) }

func (s *Service) document(key string) (config.RuntimeSettings, int64) {
	s.applyMu.Lock()
	e := s.current[key]
	s.applyMu.Unlock()
	rs, _ := decode(e)
	return rs, e.Revision
}

func (s *Service) read(ctx context.Context, key string) (Entry, bool, error) {
	if s.opts.Store != nil {
		return s.opts.Store.Get(ctx, key)
	}
	e, ok := s.m.Get(key)
	return e, ok, nil
}

// UpdateMemory merges patch (only its memory settings) over the stored
// document and stores the result for every frontend. With expected set, the
// update applies only to that revision and fails with ErrStaleRevision
// otherwise; without it, a concurrent update is merged and retried.
func (s *Service) UpdateMemory(ctx context.Context, patch config.RuntimeSettings, expected *int64, by string) (config.RuntimeSettings, int64, error) {
	return s.update(ctx, MemoryKey, patch, expected, by)
}

// UpdateRuntime is UpdateMemory for the cluster-wide runtime settings
// (config.ClusterSettingKeys) of patch.
func (s *Service) UpdateRuntime(ctx context.Context, patch config.RuntimeSettings, expected *int64, by string) (config.RuntimeSettings, int64, error) {
	return s.update(ctx, RuntimeKey, patch, expected, by)
}

// UpdateDocuments updates the memory document and the runtime document in
// one save, as UpdateMemory and UpdateRuntime do, for the patches that are
// not empty. Both expected revisions are checked before either document is
// written, so a save refused with ErrStaleRevision changes neither. It
// returns the new revisions, or on ErrStaleRevision the current ones.
func (s *Service) UpdateDocuments(ctx context.Context, memory config.RuntimeSettings, memoryExpected *int64, runtime config.RuntimeSettings, runtimeExpected *int64, by string) (memoryRev, runtimeRev int64, err error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	mem, _, err := s.read(ctx, MemoryKey)
	if err != nil {
		return 0, 0, err
	}
	rt, _, err := s.read(ctx, RuntimeKey)
	if err != nil {
		return 0, 0, err
	}
	if memoryExpected != nil && !memory.IsEmpty() && *memoryExpected != mem.Revision ||
		runtimeExpected != nil && !runtime.IsEmpty() && *runtimeExpected != rt.Revision {
		return mem.Revision, rt.Revision, fmt.Errorf("%w: memory revision %d, settings revision %d", ErrStaleRevision, mem.Revision, rt.Revision)
	}
	memoryRev, runtimeRev = mem.Revision, rt.Revision
	if !memory.IsEmpty() {
		if _, memoryRev, err = s.updateLocked(ctx, MemoryKey, memory, memoryExpected, by); err != nil {
			return memoryRev, runtimeRev, err
		}
	}
	if !runtime.IsEmpty() {
		if _, runtimeRev, err = s.updateLocked(ctx, RuntimeKey, runtime, runtimeExpected, by); err != nil {
			return memoryRev, runtimeRev, err
		}
	}
	return memoryRev, runtimeRev, nil
}

func (s *Service) update(ctx context.Context, key string, patch config.RuntimeSettings, expected *int64, by string) (config.RuntimeSettings, int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.updateLocked(ctx, key, patch, expected, by)
}

func (s *Service) updateLocked(ctx context.Context, key string, patch config.RuntimeSettings, expected *int64, by string) (config.RuntimeSettings, int64, error) {
	patch = filter(key, patch)
	for range maxCASAttempts {
		cur, _, err := s.read(ctx, key)
		if err != nil {
			return config.RuntimeSettings{}, 0, err
		}
		if expected != nil && *expected != cur.Revision {
			return config.RuntimeSettings{}, cur.Revision, fmt.Errorf("%w: revision %d, current %d", ErrStaleRevision, *expected, cur.Revision)
		}
		doc, err := decode(cur)
		if err != nil {
			return config.RuntimeSettings{}, 0, fmt.Errorf("clustersettings: reading the stored document: %w", err)
		}
		doc.MergeNonNil(patch)
		next, err := entry(key, doc, cur.Revision+1, by)
		if err != nil {
			return config.RuntimeSettings{}, 0, err
		}
		err = s.m.Set(ctx, next)
		if errors.Is(err, errConflict) {
			if expected != nil {
				return config.RuntimeSettings{}, cur.Revision, fmt.Errorf("%w: revision %d was replaced", ErrStaleRevision, *expected)
			}
			continue
		}
		if err != nil {
			return config.RuntimeSettings{}, 0, err
		}
		// Without a bus this frontend gets no delta of its own write.
		s.applyEntry(next)
		return doc, next.Revision, nil
	}
	return config.RuntimeSettings{}, 0, fmt.Errorf("clustersettings: too many concurrent updates, retry")
}

func entry(key string, doc config.RuntimeSettings, rev int64, by string) (Entry, error) {
	b, err := json.Marshal(doc) // #nosec G117 -- the cluster settings table holds the same fields as runtime_settings.json
	if err != nil {
		return Entry{}, err
	}
	return Entry{Key: key, Value: string(b), Revision: rev, UpdatedBy: by, UpdatedAt: time.Now().UTC()}, nil
}

// Seed merges env (the memory settings that this frontend's env or flags
// set) into the stored document and reports whether it stored a new
// revision. The first writer of a key wins: env only adds the keys the
// document does not hold yet, so an empty store takes all of env and a
// partial one takes the missing keys. A key whose env value differs from the
// stored one is logged, and the stored value applies.
func (s *Service) Seed(ctx context.Context, env config.RuntimeSettings, by string) (bool, error) {
	return s.seed(ctx, MemoryKey, env, config.RuntimeSettings{}, by)
}

// SeedRuntime merges this frontend's cluster-wide runtime settings into the
// stored runtime document, as Seed does, with two more rules for the
// security settings (config.SecuritySettingKeys):
//
//   - A security value that is not stricter than the default is never
//     added: one frontend must not loosen the whole cluster. The cluster
//     keeps the default until an administrator changes it in Settings.
//   - When the frontend joins with settings of its own in
//     runtime_settings.json (file, empty after the first start), a file
//     value stricter than the stored one replaces it, so an upgrade never
//     loosens what one frontend enforced. The API keys are the exception:
//     a stored list may hold keys an administrator removed, so a file never
//     adds keys to it.
//
// env holds the values of env and flags, file the cluster settings of the
// frontend's file.
func (s *Service) SeedRuntime(ctx context.Context, env, file config.RuntimeSettings, by string) (bool, error) {
	local := filter(RuntimeKey, file)
	local.MergeNonNil(filter(RuntimeKey, env))
	if unsafe := config.UnsafeSeeds(local); !unsafe.IsEmpty() {
		xlog.Warn("Not storing security settings of this frontend that are not stricter than the default; the cluster keeps its value. Change them in Settings.", "keys", unsafe.SetKeys())
		local = config.WithoutSettings(local, unsafe)
	}
	tighten := filter(RuntimeKey, file)
	tighten.ApiKeys = nil
	return s.seed(ctx, RuntimeKey, local, tighten, by)
}

func (s *Service) seed(ctx context.Context, key string, local, tighten config.RuntimeSettings, by string) (bool, error) {
	local = filter(key, local)
	for range maxCASAttempts {
		cur, ok, err := s.read(ctx, key)
		if err != nil {
			return false, err
		}
		var stored config.RuntimeSettings
		if ok {
			if stored, err = decode(cur); err != nil {
				return false, fmt.Errorf("clustersettings: reading the stored document: %w", err)
			}
		}
		stricter := config.StricterSettings(tighten, stored)
		if diff := slices.DeleteFunc(differing(local, stored), func(k string) bool {
			return slices.Contains(stricter.SetKeys(), k)
		}); len(diff) > 0 {
			xlog.Warn("The cluster settings differ from this frontend's environment or settings file; the cluster value applies. Change them in Settings.", "document", key, "keys", diff)
		}
		if keys := stricter.SetKeys(); len(keys) > 0 {
			xlog.Warn("This frontend's settings file is stricter than the cluster settings; storing the stricter value for the whole cluster", "document", key, "keys", keys)
		}
		merged := local
		merged.MergeNonNil(stored)
		merged.MergeNonNil(stricter)
		if len(merged.SetKeys()) == len(stored.SetKeys()) && stricter.IsEmpty() {
			if ok {
				s.applyEntry(cur)
			}
			return false, nil
		}
		next, err := entry(key, merged, cur.Revision+1, by)
		if err != nil {
			return false, err
		}
		err = s.m.Set(ctx, next)
		if errors.Is(err, errConflict) {
			continue // another frontend wrote first: merge with its document
		}
		if err != nil {
			return false, err
		}
		s.applyEntry(next)
		return true, nil
	}
	return false, fmt.Errorf("clustersettings: too many concurrent updates, retry")
}

// differing lists the keys env sets to a value other than the stored one.
func differing(env, stored config.RuntimeSettings) []string {
	var out []string
	storedKeys := stored.SetKeys()
	for _, key := range env.SetKeys() {
		if !slices.Contains(storedKeys, key) {
			continue
		}
		a, _ := json.Marshal(pick(env, key))
		b, _ := json.Marshal(pick(stored, key))
		if string(a) != string(b) {
			out = append(out, key)
		}
	}
	return out
}

func pick(rs config.RuntimeSettings, key string) any {
	var m map[string]any
	b, _ := json.Marshal(rs)
	_ = json.Unmarshal(b, &m)
	return m[key]
}
