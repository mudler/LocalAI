// SPDX-License-Identifier: MIT
package publishers

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/atomicfile"
	bolt "go.etcd.io/bbolt"
)

// The database lock excludes other owners. guard additionally fences external
// commits: a bbolt reader alone would not block a concurrent removal.
type Store struct {
	db        *bolt.DB
	path      string
	file      os.FileInfo
	guard     sync.RWMutex
	reviewKey [32]byte
}

var records = []byte("profiles-v1")
var history = []byte("changes-v1")

// Open opens the database under an existing, exclusively owned state directory.
func Open(dir string) (*Store, error) {
	path := filepath.Join(dir, "trusted-publishers.db")
	info, err := os.Lstat(path)
	if err == nil && (!info.Mode().IsRegular() || info.Size() == 0) {
		return nil, ErrUnavailable
	}
	fresh := errors.Is(err, os.ErrNotExist)
	if err != nil && !fresh {
		return nil, err
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	info, err = os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		_ = db.Close()
		return nil, ErrUnavailable
	}
	s := &Store{db: db, path: path, file: info}
	_, err = rand.Read(s.reviewKey[:])
	if err == nil {
		err = db.Update(func(tx *bolt.Tx) error {
			if !fresh {
				if tx.Bucket(records) == nil || tx.Bucket(history) == nil || tx.Bucket(records).Sequence() == 0 {
					return ErrUnavailable
				}
				return nil
			}
			b, e := tx.CreateBucket(records)
			if e != nil {
				return e
			}
			if _, e = tx.CreateBucket(history); e != nil {
				return e
			}
			return b.SetSequence(1)
		})
	}
	if err == nil && fresh {
		var d *os.File
		d, err = os.Open(dir)
		if err == nil {
			err = errors.Join(atomicfile.SyncDirTolerant(d), d.Close())
		}
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Do not use a stale mmap if the policy file has been removed or replaced.
func (s *Store) available() error {
	info, err := os.Lstat(s.path)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, s.file) {
		return ErrUnavailable
	}
	return nil
}
func (s *Store) Close() error {
	s.guard.Lock()
	defer s.guard.Unlock()
	return s.db.Close()
}

// BackupFile takes a consistent view of the trust store without reopening a
// file already locked by its owner. Finish the transaction before transport.
func (s *Store) BackupFile(dst string) error {
	s.guard.RLock()
	defer s.guard.RUnlock()
	if err := s.available(); err != nil {
		return err
	}
	return s.db.View(func(tx *bolt.Tx) error { return tx.CopyFile(dst, 0600) })
}

func (s *Store) Snapshot() (Snapshot, error) {
	if err := s.available(); err != nil {
		return Snapshot{}, err
	}
	var out Snapshot
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(records)
		out.Revision = b.Sequence()
		return b.ForEach(func(k, v []byte) error {
			var p Profile
			if err := json.Unmarshal(v, &p); err != nil {
				return err
			}
			if p.ID != string(k) || p.Revision == 0 || p.Revision > out.Revision || fmt.Sprintf("%x", sha256.Sum256(p.TrustedRoot)) != p.Fingerprint {
				return ErrUnavailable
			}
			out.Profiles = append(out.Profiles, p)
			return nil
		})
	})
	if err != nil {
		return Snapshot{}, err
	}
	return out, nil
}

// PublisherRevision reads the durable current generation without copying roots.
func (s *Store) PublisherRevision() (uint64, error) { return s.revision() }

func (s *Store) revision() (uint64, error) {
	if err := s.available(); err != nil {
		return 0, err
	}
	var n uint64
	e := s.db.View(func(tx *bolt.Tx) error { n = tx.Bucket(records).Sequence(); return nil })
	return n, e
}

// WithRevision serializes the final external commit against policy changes.
// The callback must not re-enter policy management.
func (s *Store) WithRevision(revision uint64, commit func() error) error {
	s.guard.RLock()
	defer s.guard.RUnlock()
	n, e := s.revision()
	if e != nil {
		return e
	}
	if n != revision {
		return ErrChanged
	}
	return commit()
}
func (s *Store) token(actor string, n uint64, p Publisher) string {
	mac := hmac.New(sha256.New, s.reviewKey[:])
	_ = json.NewEncoder(mac).Encode(struct {
		Actor     string
		Revision  uint64
		Publisher Publisher
	}{actor, n, p})
	return hex.EncodeToString(mac.Sum(nil))
}
func (s *Store) Preview(actor string, d Draft) (Review, error) {
	p, e := validate(d)
	if e != nil {
		return Review{}, e
	}
	n, e := s.revision()
	if e != nil {
		return Review{}, e
	}
	return Review{n, p, s.token(actor, n, p)}, nil
}

type Change struct {
	Actor     string    `json:"actor"`
	Time      time.Time `json:"time"`
	Operation string    `json:"operation"`
	Publisher Publisher `json:"publisher"`
	Revision  uint64    `json:"revision"`
}

func audit(tx *bolt.Tx, actor, op string, p Publisher, n uint64) error {
	raw, e := json.Marshal(Change{actor, time.Now().UTC(), op, p, n})
	if e != nil {
		return e
	}
	b := tx.Bucket(history)
	if b == nil {
		return ErrUnavailable
	}
	return b.Put(binary.BigEndian.AppendUint64(nil, n), raw)
}
func (s *Store) Save(actor string, in Enrollment) (Review, error) {
	p, e := validate(in.Draft)
	if e != nil {
		return Review{}, e
	}
	if !strings.EqualFold(in.ExpectedFingerprint, p.Fingerprint) {
		return Review{}, ErrFingerprint
	}
	s.guard.Lock()
	defer s.guard.Unlock()
	if e = s.available(); e != nil {
		return Review{}, e
	}
	e = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(records)
		if !hmac.Equal([]byte(in.ReviewToken), []byte(s.token(actor, b.Sequence(), p))) {
			return ErrChanged
		}
		n, e := b.NextSequence()
		if e != nil {
			return e
		}
		var id [16]byte
		if _, e = rand.Read(id[:]); e != nil {
			return e
		}
		p.ID = hex.EncodeToString(id[:])
		p.Revision = n
		raw, e := json.Marshal(Profile{p, in.TrustedRoot})
		if e != nil {
			return e
		}
		if e = b.Put([]byte(p.ID), raw); e != nil {
			return e
		}
		return audit(tx, actor, "add", p, n)
	})
	if e != nil {
		return Review{}, e
	}
	return Review{Revision: p.Revision, Publisher: p}, nil
}
func (s *Store) Remove(actor, id string, revision uint64) (uint64, error) {
	s.guard.Lock()
	defer s.guard.Unlock()
	if e := s.available(); e != nil {
		return 0, e
	}
	var n uint64
	e := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(records)
		if b.Sequence() != revision || b.Get([]byte(id)) == nil {
			return ErrChanged
		}
		var p Profile
		if e := json.Unmarshal(b.Get([]byte(id)), &p); e != nil {
			return e
		}
		var e error
		n, e = b.NextSequence()
		if e != nil {
			return e
		}
		if e = b.Delete([]byte(id)); e != nil {
			return e
		}
		return audit(tx, actor, "remove", p.Publisher, n)
	})
	if e != nil {
		return 0, e
	}
	return n, nil
}
