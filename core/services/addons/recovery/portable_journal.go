// SPDX-License-Identifier: MIT
package recovery

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// pending.json is the group fence, durable before the first swap. It contains
// only the previous destination policy and public receipt, never credentials.
// A binding batch has its own durable decision because it lives in another
// store. A crash between that decision and the receipt rolls forward.
type portableJournal struct {
	IDs          []string
	Op           string
	Prior        map[string]json.RawMessage `json:",omitempty"`
	WithBindings bool
	Result       PortableResult
}

func (r *Recovery) portableDir() string { return filepath.Join(r.cfg.Root, "portable") }
func (r *Recovery) pendingFile() string { return filepath.Join(r.portableDir(), "pending.json") }
func (r *Recovery) receiptFile(id string) string {
	return filepath.Join(r.portableDir(), "done-"+id+".json")
}

func readPortableJournal(path string) (portableJournal, error) {
	var j portableJournal
	raw, e := os.ReadFile(path)
	if e != nil {
		return j, e
	}
	if json.Unmarshal(raw, &j) != nil || len(j.IDs) == 0 || !validBackupID(j.Op) || !validDigest(j.Result.RestoreID) {
		return j, ErrNeedsRecovery
	}
	for _, id := range j.IDs {
		if validID(id) != nil {
			return j, ErrNeedsRecovery
		}
	}
	return j, nil
}

func validDigest(id string) bool {
	_, e := hex.DecodeString(id)
	return e == nil && len(id) == 64
}

func (r *Recovery) portableReceipt(id string) (portableJournal, error) {
	if !validDigest(id) {
		return portableJournal{}, ErrInvalid
	}
	return readPortableJournal(r.receiptFile(id))
}

func (r *Recovery) saveReceipt(j portableJournal) error {
	// Only the pending journal needs the destination's former access rules.
	j.Prior = nil
	return replaceJSON(r.receiptFile(j.Result.RestoreID), j)
}

func (r *Recovery) pendingHandoffs(ids []string) ([]Handoff, error) {
	entries, e := os.ReadDir(r.portableDir())
	if e != nil && !errors.Is(e, fs.ErrNotExist) {
		return nil, e
	}
	var out []Handoff
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "done-") {
			continue
		}
		j, e := readPortableJournal(filepath.Join(r.portableDir(), entry.Name()))
		if e != nil {
			return nil, e
		}
		if len(j.Result.Paused) > 0 && slices.ContainsFunc(ids, func(id string) bool { return slices.Contains(j.IDs, id) }) {
			out = append(out, j.Result.Handoff)
		}
	}
	return out, nil
}

func (r *Recovery) handoff(ctx context.Context, q PortableRequest) (PortableResult, error) {
	if !q.SourceStopped {
		return PortableResult{}, ErrConfirmation
	}
	j, e := r.portableReceipt(q.RestoreID)
	if e != nil {
		return PortableResult{}, e
	}
	if len(j.Result.Paused) == 0 {
		return j.Result, nil
	}
	q.IDs = j.IDs
	b, e := r.bindings(ctx, "handoff", q, nil)
	if e != nil {
		return PortableResult{}, e
	}
	j.Result.Blockers = b.Blockers
	j.Result.Paused = b.Paused
	if len(b.Blockers) > 0 {
		return j.Result, nil
	}
	return j.Result, r.saveReceipt(j)
}

func (r *Recovery) commitPortable(ctx context.Context, j portableJournal, q PortableRequest, a portableArchive) (out PortableResult, err error) {
	for _, id := range j.IDs {
		if st, e := os.Lstat(r.dataDir(id)); errors.Is(e, fs.ErrNotExist) {
			if e = os.Mkdir(r.dataDir(id), 0700); e != nil {
				return out, e
			}
		} else if e != nil || !st.IsDir() {
			return out, ErrInvalid
		}
	}
	if err = replaceJSON(r.pendingFile(), j); err != nil {
		return out, err
	}
	defer func() {
		d, stop := r.detached(ctx)
		defer stop()
		if e := r.settleReserved(d, j); e != nil {
			err = errors.Join(err, ErrNeedsRecovery, e)
		}
	}()
	for _, item := range a.Items {
		id := item.ID
		if err = r.swapIn(id, r.stagedPath(id, j.Op), r.previousPath(id, j.Op)); err != nil {
			return out, err
		}
		if err = r.installRegular(ctx, item); err != nil {
			return out, err
		}
		if err = r.applyPolicy(ctx, item, q.Users, false); err != nil {
			return out, err
		}
	}
	if err = r.hook("portable-before-commit"); err != nil {
		return out, err
	}
	if j.WithBindings {
		b, e := r.bindings(ctx, "restore", q, a.Bindings)
		if e != nil {
			return out, e
		}
		if len(b.Blockers) > 0 {
			return out, ErrMappingInvalid
		}
		j.Result.Paused = b.Paused
	}
	return j.Result, r.saveReceipt(j)
}

func (r *Recovery) settlePortable(ctx context.Context) error {
	j, e := readPortableJournal(r.pendingFile())
	if errors.Is(e, fs.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	if r.cfg.Policy == nil {
		return nil
	}
	for _, id := range j.IDs {
		release, e := r.reserve(id)
		if e != nil {
			return e
		}
		defer release()
	}
	return r.settleReserved(ctx, j)
}

func (r *Recovery) settleReserved(ctx context.Context, j portableJournal) error {
	id := j.Result.RestoreID
	_, e := r.portableReceipt(id)
	if e != nil && !errors.Is(e, fs.ErrNotExist) {
		return e
	}
	committed := e == nil
	if !committed && j.WithBindings {
		if r.cfg.Bindings == nil {
			return ErrNeedsRecovery
		}
		b, e := r.bindings(ctx, "committed", PortableRequest{IDs: j.IDs, RestoreID: id}, nil)
		if e != nil {
			return e
		}
		if string(b.Data) == "true" {
			if len(j.Result.Paused) == 0 {
				j.Result.Paused = j.IDs
			}
			if e = r.saveReceipt(j); e != nil {
				return e
			}
			committed = true
		}
	}
	for _, addon := range j.IDs {
		if !committed {
			prev := r.previousPath(addon, j.Op)
			if _, e = os.Lstat(prev); e == nil {
				// A previous directory exists only for a swapped add-on. Restore
				// its complete policy first. The directory remains the durable retry
				// marker until the exact policy is back, even during an account outage.
				if e = r.hook("portable-before-rollback"); e != nil {
					return e
				}
				policy, ok := r.cfg.Policy.(PortablePolicy)
				if !ok {
					return ErrNeedsRecovery
				}
				if e = policy.Rollback(addon, j.Prior[addon]); e != nil {
					return e
				}
				data := r.dataDir(addon)
				if e = os.RemoveAll(data); e != nil {
					return e
				}
				if e = os.Rename(prev, data); e != nil {
					return e
				}
				if e = syncPath(filepath.Dir(data)); e != nil {
					return e
				}
			} else if !errors.Is(e, fs.ErrNotExist) {
				return e
			}

		}
		if e = os.RemoveAll(r.stagedPath(addon, j.Op)); e != nil {
			return e
		}
	}
	if e = os.Remove(r.pendingFile()); e != nil {
		return e
	}
	return syncPath(r.portableDir())
}

// installRegular writes only under the fenced destination. A failed
// write or readback restores the previous directory before releasing it.
func (r *Recovery) installRegular(ctx context.Context, item portableItem) error {
	root := r.dataDir(item.ID)
	for _, f := range item.Files {
		if f.SQLite {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		file := filepath.Join(root, f.Path)
		if e := os.MkdirAll(filepath.Dir(file), 0700); e != nil {
			return e
		}
		if e := writeBytes(file, f.Content); e != nil {
			return e
		}
		if sum, _, e := hashFile(file); e != nil || sum != portableHash(f.Content) {
			return ErrBackupCorrupt
		}
	}
	return syncTree(root)
}
