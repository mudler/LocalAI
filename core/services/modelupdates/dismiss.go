package modelupdates

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mudler/LocalAI/pkg/atomicfile"
)

// DismissedFileName is the file in the models directory that lists the models
// a person chose not to track. Like CheckFileName it is a dotfile and not
// YAML, so the config loader, the directory resync and the model deletion
// ignore it, and every frontend of a cluster that shares the models directory
// reads the same list.
const DismissedFileName = "._model_updates_dismissed.json"

// ErrNotDismissable refuses to dismiss a model that is not waiting to be
// adopted: only the models of an earlier release that record no origin (the
// unknown state, reason legacy-sidecar) can be left untracked. Every other
// model has an origin and is tracked.
var ErrNotDismissable = errors.New("only a model that records no gallery origin can be left untracked")

// dismissedFile is what the file holds: the models left untracked, and when.
type dismissedFile struct {
	Models map[string]time.Time `json:"models"`
}

func dismissedFilePath(modelsPath string) string {
	return filepath.Join(modelsPath, DismissedFileName)
}

func readDismissedFile(modelsPath string) (*dismissedFile, error) {
	data, err := os.ReadFile(dismissedFilePath(modelsPath))
	if errors.Is(err, os.ErrNotExist) {
		return &dismissedFile{Models: map[string]time.Time{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var f dismissedFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", DismissedFileName, err)
	}
	if f.Models == nil {
		f.Models = map[string]time.Time{}
	}
	return &f, nil
}

func writeDismissedFile(modelsPath string, f *dismissedFile) error {
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(dismissedFilePath(modelsPath), data, 0600)
}

// DismissResult says what a SetDismissed call did, by model name.
type DismissResult struct {
	// Changed are the models whose flag is now as asked.
	Changed []string `json:"changed"`
	// Skipped are the models that cannot be dismissed (see
	// ErrNotDismissable) or that no gallery file names.
	Skipped []string `json:"skipped"`
}

// SetDismissed leaves the named models untracked, or tracks them again. A
// dismissed model is still listed by the read model, with Dismissed set and
// no need for a person, so the pages and the digest leave it out and a
// "dismissed" list can restore it. Only a model of the unknown state with
// the legacy-sidecar reason can be dismissed; an unknown name or any other
// model is reported in Skipped, and the rest is still applied. Restoring
// works for every name the file lists.
//
// The change is one atomic write of one small file. Two frontends that
// dismiss at the same moment can lose one of the two writes; the person sees
// it in the next read and repeats the click.
func (s *Service) SetDismissed(names []string, dismissed bool) (DismissResult, error) {
	res := DismissResult{Changed: []string{}, Skipped: []string{}}
	s.dismissMu.Lock()
	defer s.dismissMu.Unlock()
	file, err := readDismissedFile(s.modelsPath())
	if err != nil {
		return res, err
	}
	cf, err := readCheckFile(s.modelsPath())
	if err != nil {
		cf = &checkFile{Models: map[string]checkResult{}}
	}
	changed := false
	for _, name := range slices.Compact(slices.Sorted(slices.Values(names))) {
		_, listed := file.Models[name]
		if !dismissed {
			if listed {
				delete(file.Models, name)
				changed = true
				res.Changed = append(res.Changed, name)
			} else {
				res.Skipped = append(res.Skipped, name)
			}
			continue
		}
		it, ok := s.item(name, cf)
		if !ok || !adoptable(it) {
			res.Skipped = append(res.Skipped, name)
			continue
		}
		if !listed {
			file.Models[name] = s.opts.Now()
			changed = true
		}
		res.Changed = append(res.Changed, name)
	}
	if changed {
		if err := writeDismissedFile(s.modelsPath(), file); err != nil {
			return DismissResult{Changed: []string{}, Skipped: slices.Clone(names)}, err
		}
	}
	return res, nil
}

// adoptable is the one rule for "this model waits for an adoption".
func adoptable(it Item) bool {
	return it.State == StateUnknown && it.Reason == ReasonLegacySidecar
}

// dismissedSet reads the file; a file that cannot be read dismisses nothing.
func dismissedSet(modelsPath string) map[string]time.Time {
	f, err := readDismissedFile(modelsPath)
	if err != nil {
		return nil
	}
	return f.Models
}
