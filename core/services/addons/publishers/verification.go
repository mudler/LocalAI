// SPDX-License-Identifier: MIT
package publishers

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Verification contains only bounded identifiers. Source is the source ID,
// never its URL. Reason is a machine code, never a remote error or evidence.
type Verification struct {
	Digest    string `json:"digest"`
	Source    string `json:"source"`
	Revision  uint64 `json:"revision"`
	ProfileID string `json:"profileId,omitempty"`
	Reason    string `json:"reason"`
}

var code = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,127}$`)
var outcomes = []byte("verification-v1")

func hexID(s string, size int) bool {
	if len(s) != size || s != strings.ToLower(s) {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil
}

// RecordVerification records the decision as made, even when later revoked.
// This is an audit event, not an authorization; it never advances policy.
func (s *Store) RecordVerification(v Verification) error {
	digest, ok := strings.CutPrefix(v.Digest, "sha256:")
	if !ok || !hexID(digest, 64) || !code.MatchString(v.Source) || !code.MatchString(v.Reason) || v.Revision == 0 || (v.ProfileID != "" && !hexID(v.ProfileID, 32)) {
		return ErrInvalid
	}
	if err := s.available(); err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		if v.Revision > tx.Bucket(records).Sequence() {
			return ErrChanged
		}
		b, e := tx.CreateBucketIfNotExists(outcomes)
		if e != nil {
			return e
		}
		n, e := b.NextSequence()
		if e != nil {
			return e
		}
		raw, e := json.Marshal(struct {
			Verification
			Time time.Time `json:"time"`
		}{v, time.Now().UTC()})
		if e != nil {
			return e
		}
		return b.Put(binary.BigEndian.AppendUint64(nil, n), raw)
	})
}
