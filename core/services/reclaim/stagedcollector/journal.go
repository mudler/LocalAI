// SPDX-License-Identifier: MIT
package stagedcollector

// The record on disk is a snapshot of all models and a journal of what happened
// since. A frontend asks about and sends every file of a model, so rewriting
// the snapshot for each one costs the square of the number of files. The
// journal gets one line instead, before the call returns, and every save of
// the snapshot empties it.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mudler/xlog"
)

type journalEntry struct {
	Model string    `json:"m"`
	At    time.Time `json:"t"`
	// File is empty when only the time counts.
	File string `json:"f,omitempty"`
	// Use: the model asked about the file and did not receive it.
	Use bool `json:"u,omitempty"`
}

func (s *Store) journalPath() string { return s.o.StatePath + ".journal" }

// apply records one entry. Applying one twice changes nothing.
func (s *Store) apply(e journalEntry) {
	r := s.record(e.Model)
	if e.At.After(r.StagedAt) {
		r.StagedAt = e.At
	}
	r.used(e.At)
	switch {
	case e.File == "":
	case !e.Use:
		r.add(e.File)
	case !slices.Contains(r.Files, e.File) && !slices.Contains(r.Uses, e.File):
		r.Uses = append(r.Uses, e.File)
	}
}

// noteLocked applies an entry and appends it to the journal. The caller holds
// mu.
func (s *Store) noteLocked(e journalEntry) {
	s.apply(e)
	err := func() error {
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(s.o.StatePath), 0o750); err != nil {
			return err
		}
		f, err := os.OpenFile(s.journalPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		// The newline goes first, so that a line a crash cut short does not
		// take the next one with it.
		_, err = f.Write(append([]byte{'\n'}, line...))
		return errors.Join(err, f.Close())
	}()
	if err != nil {
		xlog.Warn("Could not record a staged file", "path", s.journalPath(), "error", err)
	}
}

// replay applies the journal an earlier run left, and saves the result.
func (s *Store) replay() error {
	data, err := os.ReadFile(s.journalPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	lines := bufio.NewScanner(bytes.NewReader(data))
	lines.Buffer(nil, len(data)+1)
	for lines.Scan() {
		var e journalEntry
		if json.Unmarshal(lines.Bytes(), &e) == nil && e.Model != "" {
			s.apply(e)
		}
	}
	// A save that was cut short can leave entries older than the snapshot.
	// Forget the files that are gone now, before a backend can create one of
	// them again and have it taken for a file that was received.
	s.pruneLocked()
	s.saveLocked()
	return lines.Err()
}
