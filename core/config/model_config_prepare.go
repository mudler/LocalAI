package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// PreparedModelConfig is an edited model config whose files are in the models
// directory. The loader does not serve it until AdoptModelConfig.
type PreparedModelConfig struct {
	// Data is the YAML to write to the model's config file. It is the edited
	// YAML plus the artifact binding that the preload resolved.
	Data []byte
	// model and mmproj are the local names the preload gave to values that are
	// URLs in Data. They are empty when no preload ran.
	model  string
	mmproj string
}

// PrepareModelConfig downloads and verifies what the single model config in
// data needs, without a change to this loader or to the config files in
// modelsPath. That work can take minutes. Until it ends, requests must keep the
// config that the cluster accepted, and another frontend that reads modelsPath
// must not find a config that this one does not serve yet.
func (bcl *ModelConfigLoader) PrepareModelConfig(data []byte, modelsPath string, opts ...ConfigLoaderOption) (*PreparedModelConfig, error) {
	dir, err := os.MkdirTemp("", "localai-model-config-")
	if err != nil {
		return nil, fmt.Errorf("prepare model config: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "model.yaml")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		return nil, fmt.Errorf("prepare model config: %w", err)
	}

	staging := NewModelConfigLoader(modelsPath,
		WithArtifactMaterializer(bcl.artifactMaterializer),
		WithPreloadDisplay(bcl.preloadRenderMode, bcl.disablePreloadColor))
	if err := staging.ReadModelConfig(file, opts...); err != nil {
		return nil, err
	}
	if err := staging.Preload(modelsPath); err != nil {
		return nil, err
	}

	prepared := &PreparedModelConfig{}
	if prepared.Data, err = os.ReadFile(file); err != nil { // #nosec G304 -- the file this function wrote
		return nil, fmt.Errorf("prepare model config: %w", err)
	}
	for _, cfg := range staging.GetAllModelsConfigs() {
		prepared.model, prepared.mmproj = cfg.Model, cfg.MMProj
	}
	return prepared, nil
}

// AdoptModelConfig starts to serve prepared, whose Data the caller wrote to
// file. It replaces the entry of that model only: a reload of the whole
// directory would also pick up changes to other models whose revisions nobody
// publishes, and the router would reject the requests for them.
func (bcl *ModelConfigLoader) AdoptModelConfig(file string, prepared *PreparedModelConfig, opts ...ConfigLoaderOption) error {
	configs, err := readModelConfigsFromFile(file, opts...)
	if err != nil {
		return err
	}
	if len(configs) != 1 {
		return fmt.Errorf("model config file %q holds %d configs, want one", file, len(configs))
	}
	cfg := configs[0]
	if valid, err := cfg.Validate(); !valid {
		return errors.Join(fmt.Errorf("model config file %q is not valid", file), err)
	}
	if prepared.model != "" {
		cfg.Model = prepared.model
	}
	if prepared.mmproj != "" {
		cfg.MMProj = prepared.mmproj
	}
	bcl.Lock()
	bcl.configs[cfg.Name] = *cfg
	callbacks := bcl.snapshotOnChangeLocked()
	bcl.Unlock()
	// A UI edit arrives here, so the watchdog must hear of it like a reload.
	// The lock is free first: a callback reads the loader.
	runOnChange(callbacks)
	return nil
}
