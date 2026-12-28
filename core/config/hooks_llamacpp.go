package config

import (
	"os"
	"path/filepath"

	gguf "github.com/gpustack/gguf-parser-go"
	"github.com/mudler/xlog"
)

func init() {
	// Register for both explicit llama-cpp and empty backend (auto-detect from GGUF file)
	RegisterBackendHook("llama-cpp", llamaCppDefaults)
	RegisterBackendHook("", llamaCppDefaults)
}

func llamaCppDefaults(cfg *ModelConfig, modelPath string) {
	llamaCppDefaultsWithParser(cfg, modelPath, gguf.ParseGGUFFile)
}

func llamaCppDefaultsWithParser(cfg *ModelConfig, modelPath string, parse func(string, ...gguf.GGUFReadOption) (*gguf.GGUFFile, error)) {
	if os.Getenv("LOCALAI_DISABLE_GUESSING") == "true" {
		xlog.Debug("llamaCppDefaults: guessing disabled")
		return
	}
	if modelPath == "" {
		return
	}

	defer func() {
		if r := recover(); r != nil {
			xlog.Error("llamaCppDefaults: panic while parsing gguf file")
		}
	}()

	// A failover chain has no model of its own. Its context_size is what a
	// target without one inherits, so a default here would give a proxied
	// target a window nobody configured.
	if cfg.IsFailover() && cfg.ContextSize == nil {
		return
	}

	// Default context size if not set, or if a context_size=-1 auto-max was
	// requested but the GGUF could not be parsed, so guessGGUFFromFile never ran
	// to resolve it. A negative value must never reach the backend.
	defer func() {
		if cfg.ContextSize == nil || *cfg.ContextSize < 0 {
			ctx := DefaultContextSize
			cfg.ContextSize = &ctx
		}
	}()

	// Aliases have no model file, but still need the context fallback above.
	if cfg.IsAlias() {
		return
	}

	guessPath := filepath.Join(modelPath, cfg.ModelFileName())

	// Startup parses every model's GGUF header to guess defaults. We only need
	// scalar metadata (architecture, head/ff counts, chat_template, token IDs,
	// MTP head) plus array *lengths* — never the array *contents*. Two options
	// keep this cheap, which matters when many models live on slow storage such
	// as a Docker volume (see https://github.com/mudler/LocalAI/issues/9790):
	//
	//   - SkipLargeMetadata: seek past large array-valued metadata (the tokenizer
	//     vocab: tokenizer.ggml.tokens/scores/merges, often >100k entries) instead
	//     of reading and allocating every element. Lengths stay populated.
	//   - UseMMap: read the header via a memory map so faulting in a few pages
	//     replaces hundreds of thousands of tiny read() syscalls (measured ~524k
	//     -> 8 for a 256k-token vocab), the dominant cost on slow filesystems.
	//
	// The mapping is released when ParseGGUFFile returns.
	// The header snapshot comes from the cache when the file identity matches;
	// otherwise the parser runs once and its result is cached.
	header, err := loadGGUFHeader(guessPath, parse)
	if err == nil {
		guessGGUFFromFile(cfg, header, 0)
	}
}
