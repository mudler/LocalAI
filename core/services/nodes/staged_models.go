// SPDX-License-Identifier: MIT
package nodes

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/xlog"
)

// StagedModelTracker is what the file server of a worker tells about the model
// files it receives (stagedcollector.Store).
type StagedModelTracker interface {
	// Touch says that a frontend asks about a file.
	Touch(model, path string)
	// Receive runs before incoming bytes of a file arrive and returns the
	// function that ends the transfer, or refuses it.
	Receive(ctx context.Context, model, path string, incoming, modelBytes int64) (done func(ok bool), err error)
}

// ErrWorkerStorageLimit is a transfer that a worker refused because the model
// does not fit the storage limits of its staged models.
var ErrWorkerStorageLimit = errors.New(workerctl.StagedStorageLimitText)

type stagingModelKey struct{}

type stagingRunKey struct{}

// stagingRun is what one staging of a model keeps between its files.
type stagingRun struct {
	// modelBytes is the size of all the files of the model.
	modelBytes int64
	// refused is the storage refusal of the node, once it gave one.
	refused error
	// files are the paths below the staging directory of the model that were
	// sent or asked about.
	files []string
}

func stagingModelBytes(ctx context.Context) int64 {
	if run, ok := ctx.Value(stagingRunKey{}).(*stagingRun); ok {
		return run.modelBytes
	}
	return 0
}

// withStagingModel marks the transfers made under ctx as files of model.
func withStagingModel(ctx context.Context, model string) context.Context {
	return context.WithValue(ctx, stagingModelKey{}, model)
}

func stagingModel(ctx context.Context) string {
	model, _ := ctx.Value(stagingModelKey{}).(string)
	return model
}

func setStagingHeader(req *http.Request, ctx context.Context) {
	if model := stagingModel(ctx); model != "" {
		req.Header.Set(workerctl.HeaderStagingModel, url.PathEscape(model))
		if n := stagingModelBytes(ctx); n > 0 {
			req.Header.Set(workerctl.HeaderStagingModelBytes, strconv.FormatInt(n, 10))
		}
	}
}

// requestStagingModelBytes is the size of the model of a file request, or 0.
func requestStagingModelBytes(r *http.Request) int64 {
	n, err := strconv.ParseInt(r.Header.Get(workerctl.HeaderStagingModelBytes), 10, 64)
	if err != nil {
		return 0
	}
	return max(n, 0)
}

// requestStagingModel is the model of a file request, or "".
func requestStagingModel(r *http.Request) string {
	model, err := url.PathUnescape(r.Header.Get(workerctl.HeaderStagingModel))
	if err != nil {
		return ""
	}
	return model
}

// storageRefusalBackoff is how long a node that refused a model for its
// storage limits is passed over for that model.
const storageRefusalBackoff = 5 * time.Minute

// storageRefusals remembers which node refused which model. It is per
// frontend: another frontend learns it from its own first attempt, and
// forgetting it costs one refused transfer.
type storageRefusals struct {
	mu    sync.Mutex
	until map[[2]string]time.Time
}

func (s *storageRefusals) add(nodeID, model string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.until == nil {
		s.until = map[[2]string]time.Time{}
	}
	s.until[[2]string{nodeID, model}] = time.Now().Add(storageRefusalBackoff)
}

func (s *storageRefusals) nodes(model string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k, t := range s.until {
		if time.Now().After(t) {
			delete(s.until, k)
		} else if k[1] == model {
			out = append(out, k[0])
		}
	}
	return out
}

// maxProbeDirs bounds the walk that looks for the probe file of a worker.
const maxProbeDirs = 20000

// probeFileName is the only kind of file name a node may ask the frontend to look
// for.
var probeFileName = regexp.MustCompile("^" + regexp.QuoteMeta(workerctl.SharedProbePrefix) + "[0-9a-f]{24}" + regexp.QuoteMeta(workerctl.MarkerSuffix) + "$")

// maxProbeNames is how many probe names of one query are looked for.
const maxProbeNames = 2

// StagedModelAnswerer answers the staged models query of a worker.
type StagedModelAnswerer struct {
	// Replicas lists the replicas recorded on a node.
	Replicas func(ctx context.Context, nodeID string) ([]NodeModel, error)
	// Config returns the configuration of a model.
	Config func(model string) (config.ModelConfig, bool)
	// ModelsPath is the models directory of this frontend.
	ModelsPath string
	// SharedModels is the shared-models mode of the cluster.
	SharedModels bool
	// Pinned names the models to keep that their configuration does not mark
	// as pinned, such as warm failover targets.
	Pinned func() []string
	// OlderWorkers reports that a backend node other than nodeID writes no
	// presence file.
	OlderWorkers func(ctx context.Context, nodeID string) (bool, error)
	// Staged returns the files this cluster staged to a node, by model. A node
	// learns nothing about any other model or file. Nil does not restrict,
	// which only specs use.
	Staged func(ctx context.Context, nodeID string) (map[string][]string, error)
	// Override returns the storage reclaim override of a node.
	Override func(ctx context.Context, nodeID string) (*workerctl.ReclaimOverride, error)
}

// Answer tells what this frontend knows about the staged models of a node.
// Everything it says allows a delete only when it is sure: a model it does not
// know gets no entry, and the worker keeps its files.
func (a StagedModelAnswerer) Answer(ctx context.Context, nodeID string, q workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
	out := &workerctl.StagedModelsAnswer{SharedModels: a.SharedModels, SharedByConfig: a.SharedModels,
		Models: map[string]workerctl.StagedModelStatus{}}
	if a.OlderWorkers != nil {
		older, err := a.OlderWorkers(ctx, nodeID)
		if err != nil {
			return nil, fmt.Errorf("looking for workers of an older version: %w", err)
		}
		out.OlderWorkers = older
	}
	if a.Override != nil {
		override, err := a.Override(ctx, nodeID)
		if err != nil {
			return nil, fmt.Errorf("reading the storage reclaim override of node %s: %w", nodeID, err)
		}
		out.Override = override
	}
	if !out.SharedModels {
		seen, complete, err := a.seesProbe(ctx, q.Probe)
		if err != nil {
			return nil, err
		}
		out.SharedModels, out.ProbeIncomplete = seen, !complete
	}
	if len(q.Models) == 0 {
		return out, nil
	}
	replicas, err := a.Replicas(ctx, nodeID)
	if err != nil {
		return nil, fmt.Errorf("listing the replicas of node %s: %w", nodeID, err)
	}
	var staged map[string][]string
	if a.Staged != nil {
		if staged, err = a.Staged(ctx, nodeID); err != nil {
			return nil, fmt.Errorf("listing the models staged to node %s: %w", nodeID, err)
		}
	}
	var pinned []string
	if a.Pinned != nil {
		pinned = a.Pinned()
	}
	for _, m := range q.Models {
		var st workerctl.StagedModelStatus
		var lastUsed time.Time
		for _, r := range replicas {
			if r.ModelName != m.Model {
				continue
			}
			st.Active = true
			if r.LastUsed.After(lastUsed) {
				lastUsed = r.LastUsed
			}
		}
		files, sent := staged[m.Model]
		if a.Staged != nil && !sent && !st.Active {
			continue
		}
		cfg, ok := a.Config(m.Model)
		if !ok {
			continue
		}
		st.Pinned = cfg.IsPinned() || slices.Contains(pinned, m.Model)
		if !lastUsed.IsZero() {
			idle := max(int64(time.Since(lastUsed)/time.Second), 0)
			st.IdleSeconds = &idle
		}
		known := make(map[string]bool, len(files))
		for _, f := range files {
			known[f] = true
		}
		for _, name := range m.Files {
			rel := filepath.FromSlash(name)
			if a.ModelsPath == "" || !filepath.IsLocal(rel) || (a.Staged != nil && !known[name]) {
				continue
			}
			if info, err := os.Stat(filepath.Join(a.ModelsPath, rel)); err == nil && info.Mode().IsRegular() {
				st.Restageable = append(st.Restageable, name)
			}
		}
		out.Models[m.Model] = st
	}
	return out, nil
}

// seesProbe reports whether one of the probe files of a worker is below the
// models directory of this frontend, through any mount or link. complete is
// false when the directory is too large to look through.
func (a StagedModelAnswerer) seesProbe(ctx context.Context, names []string) (found, complete bool, err error) {
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !probeFileName.MatchString(n) })
	names = names[:min(len(names), maxProbeNames)]
	if len(names) == 0 || a.ModelsPath == "" {
		return false, true, nil
	}
	visited := map[string]bool{}
	queue := []string{a.ModelsPath}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return false, false, err
		}
		real, err := filepath.EvalSymlinks(queue[0])
		queue = queue[1:]
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return false, false, err
		}
		if visited[real] {
			continue
		}
		if len(visited) >= maxProbeDirs {
			return false, false, nil
		}
		visited[real] = true
		// Look the names up first: a listing of a network share may be stale.
		for _, name := range names {
			if _, err := os.Lstat(filepath.Join(real, name)); err == nil {
				return true, true, nil
			}
		}
		entries, err := os.ReadDir(real)
		if err != nil {
			// A directory this frontend cannot read holds no model it serves.
			xlog.Debug("Could not read a directory while looking for the probe file of a worker", "dir", real, "error", err)
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && e.Type()&fs.ModeSymlink == 0 {
				continue
			}
			path := filepath.Join(real, e.Name())
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				queue = append(queue, path)
			}
		}
	}
	return false, true, nil
}
