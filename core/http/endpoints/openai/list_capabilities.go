package openai

import (
	"os"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	model "github.com/mudler/LocalAI/pkg/model"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"slices"
)

// ListModelCapabilitiesEndpoint is a LocalAI-specific extension of the OpenAI
// models listing. It returns the same set of models as /v1/models but enriches
// each entry with the capabilities and input/output modalities the model
// supports, so clients can decide whether an image/audio/video attachment can be
// handed to a given model directly (or must be converted/transcribed first).
//
// It is purely additive: clients that don't know about it keep using /v1/models
// and see no change.
// @Summary List available models enriched with capabilities and input/output modalities.
// @Tags models
// @Success 200 {object} schema.ModelCapabilitiesResponse "Response"
// @Router /v1/models/capabilities [get]
func ListModelCapabilitiesEndpoint(bcl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig, db ...*gorm.DB) echo.HandlerFunc {
	var authDB *gorm.DB
	if len(db) > 0 {
		authDB = db[0]
	}
	return func(c echo.Context) error {
		modelNames, err := listVisibleModelNames(c, bcl, ml, authDB)
		if err != nil {
			return err
		}

		loaded := loadedModelIDs(ml)
		dataModels := []schema.ModelCapabilities{}
		for _, m := range modelNames {
			entry := schema.ModelCapabilities{ID: m, Object: "model", Loaded: loaded[m]}
			if cfg, ok := modelConfigFor(bcl, m); ok {
				entry.Loaded = entry.Loaded || cfg.ResidentIn(loaded)
				// Mirror the request path: SetDefaults applies the application
				// default only when the model leaves context_size unset. An
				// explicit 0 or -1 falls through to the backend fallback there.
				// A proxy model runs no local context, so an unrelated local
				// application default is not its context size.
				if cfg.ContextSize == nil && appConfig != nil && appConfig.ContextSize > 0 && !cfg.IsRemoteProxy() {
					cfg.ContextSize = &appConfig.ContextSize
				}
				entry.Capabilities = cfg.Capabilities()
				entry.Description = cfg.Description
				entry.UpscaleScale = config.UpscaleScaleFromOptions(cfg)
				// Generation aliases inherit target capabilities, but the router's
				// native classifier loads the named config directly (no alias resolution).
				original, exists := bcl.GetModelConfig(m)
				if !exists || !original.NativeDecisionsEligible() {
					entry.Capabilities = slices.DeleteFunc(entry.Capabilities, func(capability string) bool {
						return capability == config.UsecaseDecisions
					})
				}
				entry.ThreeDOperations = cfg.ThreeDOperations()
				entry.InputModalities = cfg.InputModalities()
				entry.OutputModalities = cfg.OutputModalities()
				if cfg.IsRemoteProxy() {
					entry.ContextSize = remoteContextSize(cfg)
				} else if ctx := backend.EffectiveRequestContextSize(cfg); ctx > 0 {
					entry.ContextSize = ctx
				}
			}
			dataModels = append(dataModels, entry)
		}

		return c.JSON(200, schema.ModelCapabilitiesResponse{
			Object: "list",
			Data:   dataModels,
		})
	}
}

// remoteContextSize returns the context_size explicitly configured on a
// remote model, or 0 when none is declared. A proxy backend has no local
// inference context: neither the backend fallback nor an application default
// is this model's window. Reading the YAML avoids a loader-injected global
// default and lets unknown stay unknown until the upstream or an administrator
// supplies a size.
func remoteContextSize(cfg config.ModelConfig) int {
	path := cfg.GetModelConfigFile()
	if path == "" {
		if cfg.ContextSize != nil && *cfg.ContextSize > 0 {
			return *cfg.ContextSize
		}
		return 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var declared struct {
		ContextSize *int `yaml:"context_size"`
	}
	if err := yaml.Unmarshal(raw, &declared); err != nil {
		return 0
	}
	if declared.ContextSize != nil && *declared.ContextSize > 0 {
		return *declared.ContextSize
	}
	return 0
}

// modelConfigFor returns the config that describes what a listed model can
// do. An alias is a pure redirect whose own config carries no backend, so its
// capabilities, modalities and context_size would all be empty defaults;
// report the target's instead, since that is the model a request for the
// alias reaches. A dangling or chained alias returns false: the endpoint then
// reports the entry without enrichment rather than advertise defaults no
// model runs with.
func modelConfigFor(bcl *config.ModelConfigLoader, name string) (config.ModelConfig, bool) {
	cfg, ok := bcl.GetModelConfig(name)
	if !ok {
		return config.ModelConfig{}, false
	}
	resolved, _, err := bcl.ResolveAlias(&cfg)
	if err != nil {
		return config.ModelConfig{}, false
	}
	return *resolved, true
}

// loadedModelIDs returns the models that are resident now. The loader's store
// lists the models of this process and, in distributed mode, the models the
// node registry holds as loaded on healthy nodes, so one call serves both.
// It reads memory (and one registry query in distributed mode), so it is cheap
// enough for each listing.
func loadedModelIDs(ml *model.ModelLoader) map[string]bool {
	out := map[string]bool{}
	if ml == nil {
		return out
	}
	for _, m := range ml.ListLoadedModels() {
		out[m.ID] = true
	}
	return out
}
