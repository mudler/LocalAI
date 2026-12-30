// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/atomicfile"
	"github.com/mudler/LocalAI/pkg/fsperm"
)

// Store belongs to one primary. The receiver alone controls the retention
// floor and pins. There is intentionally no remote delete or restore RPC.
type Store struct {
	root         string
	floor        int
	now          func() time.Time
	mu           sync.RWMutex // held exclusively during reclamation
	metadata     sync.Mutex   // only the short catalog operations, never a file transfer
	validators   map[string]map[uint64]Validator
	activeLayout map[string]pointLayout // protected by metadata
	objects      [16]sync.Mutex         // serialize a write with quarantine of the previous generation
}

const storeMarker = ".localai-replica"

func OpenStore(root string, minimumDays int) (*Store, error) {
	if root == "" || minimumDays < 0 || minimumDays > 36500 {
		return nil, ErrInvalid
	}
	if st, err := os.Lstat(root); err == nil {
		if !st.IsDir() {
			return nil, ErrInvalid
		}
		// A typo in --root must not change permissions or reclaim objects
		// inside an unrelated, nonempty directory.
		entries, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		if len(entries) > 0 {
			b, err := os.ReadFile(filepath.Join(root, storeMarker))
			if err != nil || string(b) != "v1\n" {
				return nil, errors.New("replica root must be a new, empty or previously initialized private directory")
			}
		}
		if _, err = fsperm.CheckOrRestrict(root); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := fsperm.MkdirAll(root); err != nil {
		return nil, err
	}
	marker := filepath.Join(root, storeMarker)
	if _, err := os.Lstat(marker); errors.Is(err, fs.ErrNotExist) {
		if err := atomicfile.Write(marker, []byte("v1\n"), 0600); err != nil {
			return nil, err
		}
	}
	for _, d := range []string{"objects", "points", "staging"} {
		folder := filepath.Join(root, d)
		if st, err := os.Lstat(folder); err == nil && !st.IsDir() {
			return nil, ErrInvalid
		}
		if err := fsperm.MkdirAll(folder); err != nil {
			return nil, err
		}
	}
	return &Store{root: root, floor: minimumDays, now: func() time.Time { return time.Now().UTC() }}, nil
}

func (s *Store) object(key string) string { return filepath.Join(s.root, "objects", key[:2], key) }
func (s *Store) dir(id string) string     { return filepath.Join(s.root, "points", id) }

func (s *Store) Missing(ctx context.Context, hashes []string) ([]string, error) {
	if len(hashes) > maxBatch {
		return nil, ErrInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var missing []string
	for _, key := range hashes {
		if !validHash.MatchString(key) {
			return nil, ErrInvalid
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		st, err := os.Lstat(s.object(key))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			missing = append(missing, key)
		case err != nil:
			return nil, err
		case !st.Mode().IsRegular():
			return nil, ErrCorrupt
		}
	}
	return missing, nil
}

func (s *Store) Put(ctx context.Context, key string, b []byte) error {
	if len(b) == 0 || len(b) > ChunkSize || digest(b) != key {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	name := s.object(key)
	mu := &s.objects[key[0]%16]
	mu.Lock()
	defer mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	return atomicfile.Write(name, b, 0600)
}

// A receipt makes an immutable point available for inspection. Only Activate
// changes the set used by a default restore. Distinct returns to the same
// content get distinct IDs, so an older pin and timestamp stay intact.
func (s *Store) Commit(ctx context.Context, m Manifest) (Receipt, error) {
	raw, err := m.encode()
	if err != nil {
		return Receipt{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	sum := digest(raw)
	prior, err := s.find(ctx, m.Dataset, "")
	if err != nil && !errors.Is(err, ErrMissing) {
		return Receipt{}, err
	}
	if prior.ManifestSHA256 == sum && prior.Superseded.IsZero() {
		if err := s.present(ctx, m); err != nil {
			return Receipt{}, err
		}
		if _, err := s.load(prior); err != nil {
			return Receipt{}, err
		}
		return prior, nil
	}
	if err := s.check(ctx, m, ""); err != nil {
		return Receipt{}, err
	}
	s.metadata.Lock()
	defer s.metadata.Unlock()
	latest, err := s.find(ctx, m.Dataset, "")
	if err != nil && !errors.Is(err, ErrMissing) {
		return Receipt{}, err
	}
	if latest.ManifestSHA256 == sum && latest.Superseded.IsZero() {
		return latest, nil
	}
	now := s.now()
	if !now.After(latest.Created) {
		return Receipt{}, errors.New("replica clock moved backwards")
	}
	p := m.receipt(sum, now)
	id := p.ID
	dir := s.dir(m.Dataset)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return Receipt{}, err
	}
	if err := atomicfile.Write(filepath.Join(dir, id+".manifest"), raw, 0600); err != nil {
		return Receipt{}, err
	}
	if err := s.writeReceipt(p); err != nil {
		return Receipt{}, err
	}
	return p, atomicfile.Write(filepath.Join(dir, "HEAD"), []byte(id), 0600)
}

func (m Manifest) receipt(sum string, created time.Time) Receipt {
	p := Receipt{Envelope: m.Envelope, ID: pointID(sum, created), ManifestSHA256: sum, Created: created, Verified: created, Files: len(m.Files)}
	for _, f := range m.Files {
		if f.Kind == SQLiteLTX {
			p.SQLiteStreams++
		}
		if f.Kind == Reference {
			p.References++
		} else {
			p.Bytes += f.Size
		}
	}
	return p
}

func pointID(sum string, created time.Time) string {
	return digest([]byte(sum + created.UTC().Format(time.RFC3339Nano)))
}

func (s *Store) present(ctx context.Context, m Manifest) error {
	for _, f := range m.Files {
		for part := range f.objects {
			if err := s.presentFile(ctx, part); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) presentFile(ctx context.Context, f File) error {
	for i, key := range f.Chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := os.Lstat(s.object(key))
		if err != nil || !st.Mode().IsRegular() {
			return ErrMissing
		}
		if st.Size() != min(chunkSize(f.Kind), f.Size-int64(i)*chunkSize(f.Kind)) {
			// Missing() still sees a truncated file. Confirm the hash
			// before quarantining so a retry can upload a fresh copy.
			return s.writeFile(ctx, f, io.Discard)
		}
	}
	return nil
}

func (s *Store) writeReceipt(p Receipt) error {
	return atomicfile.WriteJSON(filepath.Join(s.dir(p.Dataset), p.ID+".json"), p, 0600)
}

func (s *Store) History(ctx context.Context, dataset string) ([]Receipt, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.history(ctx, dataset)
}

func (s *Store) history(ctx context.Context, dataset string) ([]Receipt, error) {
	if dataset == "" {
		dirs, err := os.ReadDir(filepath.Join(s.root, "points"))
		if err != nil {
			return nil, err
		}
		var all []Receipt
		for _, d := range dirs {
			if !d.IsDir() {
				continue
			}
			points, err := s.history(ctx, d.Name())
			if err != nil {
				return nil, err
			}
			all = append(all, points...)
		}
		return all, nil
	}
	if !safeID(dataset) {
		return nil, ErrInvalid
	}
	entries, err := os.ReadDir(s.dir(dataset))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var points []Receipt
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		p, err := s.find(ctx, dataset, strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			return nil, err
		}
		points = append(points, p)
	}
	slices.SortFunc(points, func(a, b Receipt) int { return b.Created.Compare(a.Created) })
	return points, nil
}

func (s *Store) load(p Receipt) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(filepath.Join(s.dir(p.Dataset), p.ID+".manifest"))
	if err != nil {
		return m, err
	}
	if digest(b) != p.ManifestSHA256 || json.Unmarshal(b, &m) != nil || !m.receipt(p.ManifestSHA256, p.Created).samePoint(p) {
		return Manifest{}, ErrCorrupt
	}
	_, err = m.encode()
	return m, err
}

func (s *Store) find(ctx context.Context, dataset, id string) (Receipt, error) {
	if !safeID(dataset) {
		return Receipt{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if id == "" {
		data, err := os.ReadFile(filepath.Join(s.dir(dataset), "HEAD"))
		if errors.Is(err, fs.ErrNotExist) {
			return Receipt{}, ErrMissing
		}
		if err != nil {
			return Receipt{}, err
		}
		id = string(data)
	}
	if !validHash.MatchString(id) {
		return Receipt{}, ErrInvalid
	}
	data, err := os.ReadFile(filepath.Join(s.dir(dataset), id+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return Receipt{}, ErrMissing
	}
	if err != nil {
		return Receipt{}, err
	}
	var p Receipt
	if json.Unmarshal(data, &p) != nil || p.Dataset != dataset || p.ID != id || p.Created.IsZero() || p.Verified.Before(p.Created) || !validHash.MatchString(p.ManifestSHA256) || pointID(p.ManifestSHA256, p.Created) != id {
		return Receipt{}, ErrCorrupt
	}
	return p, nil
}

func (s *Store) Verify(ctx context.Context, dataset, id string) (Receipt, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, err := s.find(ctx, dataset, id)
	if err != nil {
		return Receipt{}, err
	}
	m, err := s.load(p)
	if err == nil {
		err = s.check(ctx, m, "")
	}
	if err != nil {
		return Receipt{}, err
	}
	s.metadata.Lock()
	defer s.metadata.Unlock()
	p, err = s.find(ctx, dataset, p.ID)
	if err != nil {
		return Receipt{}, err
	}
	now := s.now()
	if now.Before(p.Verified) {
		return Receipt{}, errors.New("replica clock moved backwards")
	}
	p.Verified = now
	return p, s.writeReceipt(p)
}

func (s *Store) Pin(ctx context.Context, dataset, id string, pin bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.find(ctx, dataset, id)
	if err != nil {
		return err
	}
	p.Pinned = pin
	return s.writeReceipt(p)
}

// Prune walks every retained manifest before reclaiming shared chunks. A
// broken catalog stops collection. Recent uploads get time to commit, and
// commit always rejects a missing chunk even if a transfer took longer.
func (s *Store) Prune(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.history(ctx, "")
	if err != nil {
		return err
	}
	active, err := s.Current(ctx)
	// A missing catalog with existing points may be disk damage. There
	// is no safe way to infer which points the operator expects to retain.
	if err != nil && (len(all) != 0 || !errors.Is(err, ErrMissing)) {
		return err
	}
	live := map[string]bool{}
	for dataset, id := range active.Points {
		if _, err := s.find(ctx, dataset, id); err != nil {
			return err
		}
	}
	retained := map[string]string{}
	var expired []Receipt
	now := s.now()
	for _, p := range all {
		if err := ctx.Err(); err != nil {
			return err
		}
		m, err := s.load(p)
		if err != nil {
			return err
		}
		if active.Points[p.Dataset] != p.ID && !p.Pinned && p.RetentionDays > 0 {
			from := p.Superseded
			if from.IsZero() {
				from = p.Created
			}
			if now.After(from.AddDate(0, 0, max(s.floor, p.RetentionDays))) {
				expired = append(expired, p)
				continue
			}
		}
		// History is newest first within each dataset. If a newer
		// unpublished point expires, HEAD must still resolve to a survivor.
		if retained[p.Dataset] == "" {
			retained[p.Dataset] = p.ID
		}
		for _, f := range m.Files {
			for part := range f.objects {
				for _, key := range part.Chunks {
					live[key] = true
				}
			}
		}
	}
	// Validate the complete catalog before doing the first destructive step.
	for _, p := range expired {
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := s.dir(p.Dataset)
		head := filepath.Join(dir, "HEAD")
		b, err := os.ReadFile(head)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if string(b) == p.ID {
			if next := retained[p.Dataset]; next != "" {
				if err := atomicfile.Write(head, []byte(next), 0600); err != nil {
					return err
				}
			} else if err := os.Remove(head); err != nil {
				return err
			}
		}
		stem := filepath.Join(dir, p.ID)
		if err := os.Remove(stem + ".json"); err != nil {
			return err
		}
		if err := os.Remove(stem + ".manifest"); err != nil {
			return err
		}
	}
	return filepath.WalkDir(filepath.Join(s.root, "objects"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() || !validHash.MatchString(strings.TrimSuffix(d.Name(), ".corrupt")) || live[d.Name()] {
			return nil
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		if st.ModTime().Before(now.Add(-24 * time.Hour)) {
			return os.Remove(path)
		}
		return nil
	})
}

// Restore stages everything outside the target. It never opens a live data
// directory or runs restored executables. Only points in the last published
// set are restored by default. An explicit selection must include dependencies.
func (s *Store) Restore(ctx context.Context, into string, selection map[string]string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if into == "" {
		return ErrInvalid
	}
	if _, err := os.Lstat(into); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("restore directory must be new")
	}
	dir, err := os.MkdirTemp(filepath.Dir(into), ".restore-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err = fsperm.Restrict(dir); err != nil {
		return err
	}
	if len(selection) == 0 {
		active, err := s.Current(ctx)
		if err != nil {
			return err
		}
		selection = active.Points
		if err := atomicfile.WriteJSON(filepath.Join(dir, "recovery-set.json"), active, 0600); err != nil {
			return err
		}
	}
	if len(selection) == 0 {
		return ErrMissing
	}
	var report []Receipt
	layouts := make(map[string]pointLayout, len(selection))
	for dataset, id := range selection {
		p, err := s.find(ctx, dataset, id)
		if err != nil {
			return err
		}
		m, err := s.load(p)
		if err != nil {
			return err
		}
		layouts[dataset] = layoutOf(m)
		for _, dep := range m.Dependencies {
			if _, ok := selection[dep]; !ok {
				return fmt.Errorf("%s needs %s", dataset, dep)
			}
		}
		if err = s.check(ctx, m, dir); err != nil {
			return fmt.Errorf("restore %s: %w", dataset, err)
		}
		report = append(report, p)
		if err = atomicfile.WriteJSON(filepath.Join(dir, "."+dataset+".manifest"), m, 0600); err != nil {
			return err
		}
	}
	if err := validateLayout(layouts); err != nil {
		return err
	}
	if err = atomicfile.WriteJSON(filepath.Join(dir, "recovery.json"), report, 0600); err != nil {
		return err
	}
	return os.Rename(dir, into)
}

func (s *Store) Latest(ctx context.Context, id string) (Receipt, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.find(ctx, id, "")
}
