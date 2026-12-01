// SPDX-License-Identifier: MIT
package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// Types are the Studio workspaces that keep a history. 3D is not one of them:
// its entries carry the model file and stay in the browser.
var Types = []string{"image", "video", "tts", "sound", "audio-transform", "diarization"}

// Limits. The host bounds one payload, so a list of one workspace is bounded
// too: MaxList entries of MaxEntryBytes and MaxTombstones tombstones fit in
// one answer.
const (
	// MaxEntryBytes bounds one entry: a prompt, a few parameters and the
	// links of the results. The files themselves stay where the generation
	// wrote them; an entry only names them.
	MaxEntryBytes = 8 << 10
	// MaxPerType is how many live entries an owner keeps in one workspace.
	// A save beyond it turns the oldest entries into tombstones.
	MaxPerType = 1000
	// MaxTombstones is how many deletions of one workspace an owner keeps,
	// the newest ones.
	MaxTombstones = 500
	// MaxList is the most entries one list returns: the newest ones.
	MaxList = 100
	// MaxID is the longest entry id.
	MaxID = 64
)

var (
	ErrInvalid = errors.New("invalid entry")
	// ErrDeleted answers a write to an entry the owner deleted. The tombstone
	// stays so that a browser with a stale copy cannot bring it back.
	ErrDeleted = errors.New("the entry was deleted")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Entry is one Studio generation: the record as the Studio writes it (prompt,
// model, parameters, result links, lineage), kept as it is, plus the fields
// the sync needs.
type Entry struct {
	ID    string          `json:"id"`
	Type  string          `json:"type"`
	Entry json.RawMessage `json:"entry"`
	// CreatedAt and UpdatedAt are the Studio's own times, in Unix
	// milliseconds. A zero is stamped with the time of the save.
	CreatedAt int64 `json:"createdAt"`
	UpdatedAt int64 `json:"updatedAt"`
	// Version is 1 on the first save and grows with every later write,
	// the delete included. It is ignored on input.
	Version int64 `json:"version"`
}

// Tombstone marks an entry the owner deleted.
type Tombstone struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Version   int64  `json:"version"`
	DeletedAt int64  `json:"deletedAt"`
}

var idShape = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func checkID(id string) error {
	if !idShape.MatchString(id) {
		return invalid("an id is 1 to %d letters, digits, dots, dashes or underscores", MaxID)
	}
	return nil
}

func checkType(t string) error {
	if !slices.Contains(Types, t) {
		return invalid("%q is not a Studio workspace", t)
	}
	return nil
}

// normalize checks an entry that is about to be stored and compacts its
// record.
func normalize(e *Entry) error {
	if err := checkID(e.ID); err != nil {
		return err
	}
	if err := checkType(e.Type); err != nil {
		return err
	}
	if e.CreatedAt < 0 || e.UpdatedAt < 0 {
		return invalid("a time is a positive number of milliseconds")
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(e.Entry, &obj) != nil || obj == nil {
		return invalid("the record of an entry is a JSON object")
	}
	var b bytes.Buffer
	if err := json.Compact(&b, e.Entry); err != nil {
		return invalid("the record of an entry is a JSON object")
	}
	if b.Len() > MaxEntryBytes {
		return invalid("the record of an entry has more than %d bytes", MaxEntryBytes)
	}
	e.Entry = b.Bytes()
	return nil
}
