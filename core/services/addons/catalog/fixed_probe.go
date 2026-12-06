// SPDX-License-Identifier: MIT
package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	"github.com/mudler/LocalAI/pkg/oci/ociindex"
)

type SourceEvidence struct {
	ID       string `json:"id"`
	Kind     Kind   `json:"kind"`
	Verified bool   `json:"verified"`
	Digest   string `json:"digest,omitempty"`
	Entries  int    `json:"entries,omitempty"`
}
type LibraryReadiness struct {
	Ready   bool             `json:"ready"`
	Sources []SourceEvidence `json:"sources"`
}

// ProbeFixedSources accepts a request from a verified installed receipt, not
// caller-supplied URLs. Each read is pinned to the digest it actually verified.
// No TTL hit or stale cache fallback qualifies. Report no upstream error body.
func (s *Sources) ProbeFixedSources(ctx context.Context, raw json.RawMessage, hosts []string, countGallery func(string, []byte) int) LibraryReadiness {
	out := LibraryReadiness{Sources: []SourceEvidence{}}
	es, err := parseFixedSources(raw)
	if err != nil {
		return out
	}
	configured := func() bool {
		for _, e := range es {
			src, ok := s.Configured(e.ID)
			if !ok || !e.matches(src) {
				return false
			}
		}
		return true
	}
	matched := configured()
	out.Ready = matched
	for _, e := range es {
		row := SourceEvidence{ID: e.ID, Kind: e.Kind}
		u, err := url.Parse(e.URL)
		if err != nil {
			out.Ready = false
			out.Sources = append(out.Sources, row)
			continue
		}
		host, ok := contract.NormalizeCredentialHost(u.Host)
		if matched && ok && slices.Contains(hosts, host) && ctx.Err() == nil {
			row = s.probeIndex(ctx, e, countGallery)
		}
		out.Sources = append(out.Sources, row)
		out.Ready = out.Ready && row.Verified
	}
	out.Ready = out.Ready && configured()
	return out
}

func (e fixedSource) matches(src Source) bool {
	if !src.Enabled || src.FromFile || src.Default || src.Removed || src.Suspended || src.URL != e.URL || src.Name != e.Name || src.Policy != e.Policy || len(src.Mirrors) != 0 || src.AuthReference != "" || src.AllowLoopbackHTTP || !sameImagePolicy(src.ImagePolicy, e.ImagePolicy) {
		return false
	}
	if e.Kind == KindAddon {
		return (src.Kind == "" || src.Kind == KindAddon) && src.Format == ""
	}
	return src.Fixed && src.Kind == e.Kind && src.Format == FormatGallery
}

func sameImagePolicy(a, b *VerificationPolicy) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func (s *Sources) probeIndex(ctx context.Context, e fixedSource, countGallery func(string, []byte) int) SourceEvidence {
	row := SourceEvidence{ID: e.ID, Kind: e.Kind}
	opts := ociindex.Options{ArtifactType: LibraryArtifactType, IndexFile: libraryIndexFile, MaxLayers: maxLibraryArtifactLayers, MaxBytes: maxLibraryArtifactBytes}
	var match *cosignverify.PublisherMatch
	var rows []Release
	var indexed IndexResult
	var count int
	if e.Kind == KindAddon {
		// Refresh holds the same lock from source lookup through disk and resolver
		// publication. Never write into a cache for a source changed since preflight.
		s.mu.Lock()
		defer s.mu.Unlock()
		src, ok := s.sources[e.ID]
		if !ok || !e.matches(src) {
			return row
		}
		opts.CacheDir = s.libraryCacheDir(src)
		// Validate before ociindex replaces the resolver's last good on-disk copy.
		opts.Usable = func(body []byte) bool {
			var err error
			rows, indexed, err = parseFetchedIndex(src, body, match)
			if err != nil {
				return false
			}
			for _, r := range rows {
				if r.EntryKind() == KindAddon {
					count++
				}
			}
			// A private backend-only index withdraws old rows but is not ready.
			return count > 0 || (match != nil && len(indexed.Skipped) > 0)
		}
	} else {
		dir, err := os.MkdirTemp(filepath.Dir(s.path), ".probe-*")
		if err != nil {
			return row
		}
		defer func() { _ = os.RemoveAll(dir) }()
		opts.CacheDir = filepath.Join(dir, "index")
		opts.ArtifactType = "application/vnd.localai.gallery.v1"
		opts.MaxLayers = 512
		opts.MaxBytes = 64 << 20
	}
	opts.Keep = func() bool { return match == nil }
	var digest string
	opts.Verify = func(ctx context.Context, ref string) error {
		var err error
		if e.Kind == KindAddon {
			match, err = s.verifyIndex(ctx, s.sources[e.ID], ref)
		} else {
			err = verifyLibraryArtifact(ctx, e.Policy, ref, s.signatureTrust)
		}
		if err != nil {
			return err
		}
		_, digest, _ = strings.Cut(ref, "@")
		return nil
	}
	body, err := ociindex.Fetch(ctx, ociReference(e.URL), opts)
	if err != nil || digest == "" {
		return row
	}
	if e.Kind == KindAddon {
		// Fetch can return verified bytes even when disk cache publication failed.
		// Do not announce readiness if a subsequent refresh could restore older bytes.
		if match != nil {
			if !s.currentIndexRevision(match.Revision) {
				return row
			}
		} else {
			disk, err := os.ReadFile(filepath.Join(opts.CacheDir, opts.IndexFile))
			if err != nil || !bytes.Equal(body, disk) {
				return row
			}
		}
		now := time.Now().UTC()
		s.publishReleases(RefreshResult{SourceID: e.ID, CheckedAt: now}, rows, indexed, match)
	} else if countGallery != nil {
		count = countGallery(string(e.Kind), body)
	}
	if count > 0 {
		row.Verified, row.Digest, row.Entries = true, digest, count
	}
	return row
}
