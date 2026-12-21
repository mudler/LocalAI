// SPDX-License-Identifier: MIT
package upgraderun

import (
	"context"
	"strconv"
	"time"
)

// A package issue belongs to the installation that the run tried to replace.
// Starting or enabling an add-on does not change its generation.
const extraGeneration = "installed_generation"

// AddonInstallation is the subset of the owner's installed list needed for
// update checks and for resolving issues. A complete empty list means removal.
type AddonInstallation struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	SourceID    string `json:"sourceId"`
	Generation  uint64 `json:"generation"`
	Digest      string `json:"digest"`
	InstalledAt string `json:"installedAt"`
}

// InstallationReader supplies one complete snapshot from the add-on owner.
type InstallationReader func(context.Context) ([]AddonInstallation, error)

func (read InstallationReader) snapshot(ctx context.Context) map[string]AddonInstallation {
	list, err := read(ctx)
	if err != nil || list == nil {
		return nil
	}
	byID := make(map[string]AddonInstallation, len(list))
	for _, rec := range list {
		if rec.ID == "" || rec.Generation == 0 {
			return nil
		}
		byID[rec.ID] = rec
	}
	return byID
}

// resolve annotates read copies only. Read once per request, lazily, as the
// caller (never as a historical actor). A failed read proves no resolution.
func (read InstallationReader) resolve(ctx context.Context, runs ...Run) {
	if read == nil || ActorFrom(ctx) == "" {
		return
	}
	var installed map[string]AddonInstallation
	for _, run := range runs {
		if run.Active() {
			continue
		}
		for i := range run.Items {
			it := &run.Items[i]
			if it.Kind != KindAddon || !retryablePhase(it) {
				continue
			}
			if installed == nil {
				installed = read.snapshot(ctx)
				if installed == nil {
					return
				}
			}
			current, present := installed[it.Name]
			if !present || current.supersedes(it, run.FinishedAt) {
				it.Resolved = true
				it.Retryable = false
			}
		}
	}
}

func (current AddonInstallation) supersedes(it *Item, finished *time.Time) bool {
	if raw, ok := it.Extra[extraGeneration]; ok {
		generation, err := strconv.ParseUint(raw, 10, 64)
		return err == nil && generation > 0 && current.Generation > generation
	}
	// Older runs pinned the original package but did not record its generation.
	// A reinstall can also replace the installation with the same package.
	previous := it.Extra[ExtraExpectedDigest]
	if previous != "" && current.Digest != "" && previous != current.Digest {
		return true
	}
	when, err := time.Parse(time.RFC3339, current.InstalledAt)
	return err == nil && finished != nil && when.After(*finished)
}
