// SPDX-License-Identifier: MIT
package publishers

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func draft(t *testing.T) Draft {
	t.Helper()
	raw, e := os.ReadFile("testdata/root.json")
	if e != nil {
		t.Fatal(e)
	}
	return Draft{"A", raw, "https://issuer.example", "user@example.org", []string{"r.example/t/b", "r.example/t/a"}}
}
func TestPolicy(t *testing.T) {
	dir := t.TempDir()
	s, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	d := draft(t)
	r, e := s.Preview("alice", d)
	if e != nil || r.Publisher.Fingerprint != fmt.Sprintf("%x", sha256.Sum256(d.TrustedRoot)) || r.Publisher.Repositories[0] != "r.example/t/a" {
		t.Fatal(r, e)
	}
	in := Enrollment{d, r.Publisher.Fingerprint, r.ReviewToken}
	bad := in
	bad.ExpectedFingerprint = "bad"
	if _, e = s.Save("alice", bad); !errors.Is(e, ErrFingerprint) {
		t.Fatal(e)
	}
	bad = in
	bad.Label = "B"
	if _, e = s.Save("alice", bad); !errors.Is(e, ErrChanged) {
		t.Fatal(e)
	}
	if _, e = s.Save("bob", in); !errors.Is(e, ErrChanged) {
		t.Fatal(e)
	}
	saved, e := s.Save("alice", in)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Save("alice", in); !errors.Is(e, ErrChanged) {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	snap, e := s.Snapshot()
	if e != nil || snap.Revision != saved.Revision || len(snap.Profiles) != 1 || !bytes.Equal(snap.Profiles[0].TrustedRoot, d.TrustedRoot) {
		t.Fatal(snap, e)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error)
	go func() { done <- s.WithRevision(saved.Revision, func() error { close(entered); <-release; return nil }) }()
	<-entered
	removed := make(chan error)
	go func() { _, e := s.Remove("bob", saved.Publisher.ID, saved.Revision); removed <- e }()
	select {
	case <-removed:
		t.Fatal("removal overtook commit")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	if e = <-removed; e != nil {
		t.Fatal(e)
	}
	if e = s.WithRevision(saved.Revision, func() error { t.Fatal("stale commit"); return nil }); e != ErrChanged {
		t.Fatal(e)
	}
	snap, e = s.Snapshot()
	if e != nil || len(snap.Profiles) != 0 || snap.Revision != saved.Revision+1 {
		t.Fatal(snap, e)
	}
	e = s.db.View(func(tx *bolt.Tx) error {
		var changes []Change
		e := tx.Bucket(history).ForEach(func(_, v []byte) error {
			var c Change
			if err := json.Unmarshal(v, &c); err != nil {
				return err
			}
			changes = append(changes, c)
			return nil
		})
		if len(changes) != 2 || changes[0].Actor != "alice" || changes[1].Actor != "bob" || changes[1].Publisher.Fingerprint != saved.Publisher.Fingerprint || changes[1].Operation != "remove" {
			t.Fatal(changes)
		}
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	if e = s.WithRevision(snap.Revision, func() error { t.Fatal("closed store committed"); return nil }); e == nil {
		t.Fatal("closed store passed")
	}
}
func TestInvalidDraft(t *testing.T) {
	d := draft(t)
	for _, v := range []string{"busybox", "org/repo", "example.org", "r.example/*", "r.example/t:tag", "r.example/t@sha256:" + strings.Repeat("0", 64), "R.example/t", "r.example/t/../x", "r.example/t/"} {
		if _, e := CanonicalRepository(v); e == nil {
			t.Errorf("accepted %s", v)
		}
	}
	for _, r := range [][]byte{nil, []byte(`{}`), []byte(`{"mediaType":"application/vnd.dev.sigstore.bundle+json;version=0.1"}`), []byte("-----BEGIN PRIVATE KEY-----"), make([]byte, MaxRootBytes+1)} {
		d.TrustedRoot = r
		if _, e := validate(d); e != ErrInvalid {
			t.Fatal(e)
		}
	}
}

func TestAuditFailureRollsBackEnrollment(t *testing.T) {
	s, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	d := draft(t)
	r, e := s.Preview("alice", d)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(history) }); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Save("alice", Enrollment{d, r.Publisher.Fingerprint, r.ReviewToken}); e != ErrUnavailable {
		t.Fatal(e)
	}
	snap, e := s.Snapshot()
	if e != nil || snap.Revision != r.Revision || len(snap.Profiles) != 0 {
		t.Fatal(snap, e)
	}
}

func TestVerificationAudit(t *testing.T) {
	dir := t.TempDir()
	s, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	v := Verification{Digest: "sha256:" + strings.Repeat("a", 64), Source: "local-file", Revision: 1, Reason: "unrecognized"}
	if e = s.RecordVerification(v); e != nil {
		t.Fatal(e)
	}
	bad := v
	bad.Source = "https://user:password@registry.example"
	if e = s.RecordVerification(bad); e != ErrInvalid {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	e = s.db.View(func(tx *bolt.Tx) error {
		if tx.Bucket(records).Sequence() != 1 || tx.Bucket(outcomes).Stats().KeyN != 1 {
			t.Fatal("wrong policy revision or audit count")
		}
		_, raw := tx.Bucket(outcomes).Cursor().First()
		var got struct {
			Verification
			Time time.Time
		}
		if e := json.Unmarshal(raw, &got); e != nil {
			return e
		}
		if got.Verification != v || got.Time.IsZero() {
			t.Fatal(got)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
}

func TestUnlinkedPolicyIsNotCurrent(t *testing.T) {
	s, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = os.Remove(s.path); e != nil {
		t.Skip("platform refuses to unlink an open database")
	}
	if _, e = s.Snapshot(); e != ErrUnavailable {
		t.Fatal(e)
	}
	if e = s.WithRevision(1, func() error { t.Fatal("orphaned database permitted commit"); return nil }); e != ErrUnavailable {
		t.Fatal(e)
	}
}
