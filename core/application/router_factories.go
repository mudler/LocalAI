package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/routing/corpus"
	"github.com/mudler/LocalAI/core/services/routing/router"
	"github.com/mudler/LocalAI/pkg/reasoning"
	"gopkg.in/yaml.v3"
)

// adapterConfig resolves a model name to its runtime ModelConfig, or nil when
// unknown. LoadModelConfigFileByNameDefaultOptions never returns nil — for an
// unknown name it returns a defaults-filled stub with an empty Name (the YAML
// `name:` field is required by Validate), which is how we tell the two apart.
func (a *Application) adapterConfig(modelName string) *config.ModelConfig {
	cfg, err := a.backendLoader.LoadModelConfigFileByNameDefaultOptions(modelName, a.applicationConfig)
	if err != nil || cfg == nil || cfg.Name == "" {
		return nil
	}
	return cfg
}

// resolvedAdapterConfig is adapterConfig plus a single alias hop: an alias
// name (e.g. the model an automation node references) resolves to its target's
// full config, the same way LoadResolvedModelConfig does, so inference does
// not fail downstream on the alias stub's empty Backend. Non-alias names are
// returned unchanged, with the same loader default options (threads, context
// size, f16, debug, ModelPath). Like adapterConfig it returns nil for unknown
// names, and it re-resolves on every call so edits take effect at once.
func (a *Application) resolvedAdapterConfig(modelName string) *config.ModelConfig {
	cfg := a.adapterConfig(modelName)
	if cfg == nil {
		return nil
	}
	resolved, _, err := a.backendLoader.ResolveAlias(cfg)
	if err != nil || resolved == nil || resolved.Name == "" {
		return nil
	}
	return resolved
}

// ModelConfigLookup is the lookup the router middleware's classifier validator
// uses to confirm classifier_model declares FLAG_SCORE before binding it.
func (a *Application) ModelConfigLookup() func(modelName string) *config.ModelConfig {
	return a.adapterConfig
}

// The router-facing factories below (Scorer, Embedder, Reranker, TokenCounter)
// bind a model NAME at construction and re-resolve the CONFIG on every call.
// Capturing the config at construction would bake in whatever state
// adapterConfig saw first — including a stub returned before the YAML reached
// bcl.configs (e.g. /import-model or gallery install racing startup). The
// classifier registry caches factories by router-config fingerprint, so a
// once-stale capture stays stale until the router config is edited.

func (a *Application) Scorer(modelName string) backend.Scorer {
	if a.adapterConfig(modelName) == nil {
		return nil
	}
	return &lazyScorer{app: a, modelName: modelName}
}

type lazyScorer struct {
	app       *Application
	modelName string
}

func (l *lazyScorer) Score(ctx context.Context, prompt string, stablePrefixLen int, candidates []string) ([]backend.CandidateScore, error) {
	cfg := l.app.adapterConfig(l.modelName)
	if cfg == nil {
		return nil, fmt.Errorf("scorer: model %q no longer available", l.modelName)
	}
	return backend.NewScorer(l.app.modelLoader, *cfg, l.app.applicationConfig).Score(ctx, prompt, stablePrefixLen, candidates)
}

// TokenCounter returns a func so the middleware's literal field type accepts
// it as a method value without importing core/http/middleware from here.
func (a *Application) TokenCounter(modelName string) router.Tokenizer {
	if a.adapterConfig(modelName) == nil {
		return nil
	}
	return func(ctx context.Context, text string) (int, error) {
		cfg := a.adapterConfig(modelName)
		if cfg == nil {
			return 0, fmt.Errorf("token counter: model %q no longer available", modelName)
		}
		resp, err := backend.ModelTokenizeCtx(ctx, text, a.modelLoader, *cfg, a.applicationConfig)
		if err != nil {
			return 0, err
		}
		return len(resp.Tokens), nil
	}
}

func (a *Application) Reranker(modelName string) backend.Reranker {
	if a.adapterConfig(modelName) == nil {
		return nil
	}
	return &lazyReranker{app: a, modelName: modelName}
}

type lazyReranker struct {
	app       *Application
	modelName string
}

func (l *lazyReranker) Rerank(ctx context.Context, query string, documents []string) ([]backend.RerankResult, error) {
	cfg := l.app.adapterConfig(l.modelName)
	if cfg == nil {
		return nil, fmt.Errorf("reranker: model %q no longer available", l.modelName)
	}
	return backend.NewReranker(l.app.modelLoader, *cfg, l.app.applicationConfig).Rerank(ctx, query, documents)
}

func (a *Application) Embedder(modelName string) backend.Embedder {
	if a.adapterConfig(modelName) == nil {
		return nil
	}
	return &lazyEmbedder{app: a, modelName: modelName}
}

// EmbedderFingerprint returns a stable identity for the embedding space a
// named model currently produces. The effective config covers backend and
// embedding-affecting options; declared download checksums are part of that
// config, while local artifact stat data detects the common in-place file
// replacement case. Remote services without a stable artifact identity can
// use router.knn.embedding_revision to force invalidation explicitly.
func (a *Application) EmbedderFingerprint(modelName string) (string, error) {
	cfg := a.adapterConfig(modelName)
	if cfg == nil {
		return "", fmt.Errorf("embedding model %q not available", modelName)
	}
	// Reasoning never changes the embedding space, but a chat request against
	// this model may persist probed reasoning slots into the shared config
	// (persistProbedReasoning). Hashing them would move the fingerprint on
	// such a request and leave every knn router built on this embedder failing
	// with ErrLiveEmbeddingMismatch until restart.
	hashed := *cfg
	hashed.ReasoningConfig = reasoning.Config{}
	raw, err := yaml.Marshal(&hashed)
	if err != nil {
		return "", fmt.Errorf("fingerprint embedding model %q config: %w", modelName, err)
	}
	h := sha256.New()
	_, _ = h.Write(raw)

	paths := map[string]struct{}{}
	for _, name := range append([]string{cfg.Model, cfg.MMProj}, downloadFileNames(cfg)...) {
		if name == "" || strings.Contains(name, "://") {
			continue
		}
		if !filepath.IsAbs(name) {
			name = filepath.Join(a.applicationConfig.SystemState.Model.ModelsPath, name)
		}
		paths[filepath.Clean(name)] = struct{}{}
	}
	ordered := make([]string, 0, len(paths))
	for path := range paths {
		ordered = append(ordered, path)
	}
	sort.Strings(ordered)
	for _, path := range ordered {
		_, _ = h.Write([]byte("\x00" + path))
		fi, statErr := os.Stat(path)
		if statErr != nil {
			_, _ = h.Write([]byte("\x00missing"))
			continue
		}
		_, _ = fmt.Fprintf(h, "\x00%d\x00%d\x00%s", fi.Size(), fi.ModTime().UnixNano(), fi.Mode().String())
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func downloadFileNames(cfg *config.ModelConfig) []string {
	out := make([]string, 0, len(cfg.DownloadFiles))
	for _, f := range cfg.DownloadFiles {
		out = append(out, f.Filename)
	}
	return out
}

type lazyEmbedder struct {
	app       *Application
	modelName string
}

func (l *lazyEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	cfg := l.app.adapterConfig(l.modelName)
	if cfg == nil {
		return nil, fmt.Errorf("embedder: model %q no longer available", l.modelName)
	}
	return backend.NewEmbedder(l.app.modelLoader, *cfg, l.app.applicationConfig).Embed(ctx, text)
}

// VectorStore takes a store name, not a model name — no adapterConfig, no
// staleness to avoid.
func (a *Application) VectorStore(storeName string) backend.VectorStore {
	return backend.NewVectorStore(a.modelLoader, a.applicationConfig, a.backendLoader, storeName)
}

// RouterCorpus returns the process-wide KNN corpus manager, built in
// newApplication.
func (a *Application) RouterCorpus() *corpus.Manager {
	return a.routerCorpus
}
