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
	"slices"
	"strings"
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
	Receive(ctx context.Context, model, path string, incoming int64) (done func(ok bool), err error)
}

// ErrWorkerStorageLimit is a transfer that a worker refused because the model
// does not fit the storage limits of its staged models.
var ErrWorkerStorageLimit = errors.New(workerctl.StagedStorageLimitText)

type stagingModelKey struct{}

// withStagingModel marks the transfers made under ctx as files of model.
func withStagingModel(ctx context.Context, model string) context.Context {
	return context.WithValue(ctx, stagingModelKey{}, model)
}

func stagingModel(ctx context.Context) string {
	model, _ := ctx.Value(stagingModelKey{}).(string)
	return model
}

func setStagingHeader(req *http.Request, model string) {
	if model != "" {
		req.Header.Set(workerctl.HeaderStagingModel, url.PathEscape(model))
	}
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
}

// Answer tells what this frontend knows about the staged models of a node.
// Everything it says allows a delete only when it is sure: a model it does not
// know gets no entry, and the worker keeps its files.
func (a StagedModelAnswerer) Answer(ctx context.Context, nodeID string, q workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
	out := &workerctl.StagedModelsAnswer{SharedModels: a.SharedModels, Models: map[string]workerctl.StagedModelStatus{}}
	if !out.SharedModels {
		seen, err := a.seesProbe(q.Probe)
		if err != nil {
			return nil, err
		}
		out.SharedModels = seen
	}
	replicas, err := a.Replicas(ctx, nodeID)
	if err != nil {
		return nil, fmt.Errorf("listing the replicas of node %s: %w", nodeID, err)
	}
	for _, m := range q.Models {
		cfg, ok := a.Config(m.Model)
		if !ok {
			continue
		}
		st := workerctl.StagedModelStatus{Pinned: cfg.IsPinned()}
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
		if !lastUsed.IsZero() {
			idle := max(int64(time.Since(lastUsed)/time.Second), 0)
			st.IdleSeconds = &idle
		}
		for _, name := range m.Files {
			rel := filepath.FromSlash(name)
			if a.ModelsPath == "" || !filepath.IsLocal(rel) {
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
// models directory of this frontend, through any mount or link.
func (a StagedModelAnswerer) seesProbe(names []string) (bool, error) {
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return !strings.HasPrefix(n, workerctl.SharedProbePrefix) || filepath.Base(n) != n
	})
	if len(names) == 0 || a.ModelsPath == "" {
		return false, nil
	}
	visited := map[string]bool{}
	var walk func(dir string) (bool, error)
	walk = func(dir string) (bool, error) {
		real, err := filepath.EvalSymlinks(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		} else if err != nil {
			return false, err
		}
		if visited[real] {
			return false, nil
		}
		visited[real] = true
		// Look the names up first: a listing of a network share may be stale.
		for _, name := range names {
			if _, err := os.Lstat(filepath.Join(real, name)); err == nil {
				return true, nil
			}
		}
		entries, err := os.ReadDir(real)
		if err != nil {
			xlog.Debug("Could not read a directory while looking for the probe file of a worker", "dir", real, "error", err)
			return false, nil
		}
		for _, e := range entries {
			if !e.IsDir() && e.Type()&fs.ModeSymlink == 0 {
				continue
			}
			path := filepath.Join(real, e.Name())
			if info, err := os.Stat(path); err != nil || !info.IsDir() {
				continue
			}
			if found, err := walk(path); found || err != nil {
				return found, err
			}
		}
		return false, nil
	}
	return walk(a.ModelsPath)
}
