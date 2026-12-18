package importers

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/downloader"
	"github.com/mudler/LocalAI/pkg/functions"
	hfapi "github.com/mudler/LocalAI/pkg/huggingface-api"
	"go.yaml.in/yaml/v2"
)

var _ Importer = &DS4Importer{}

// DS4Importer detects DeepSeek V4 Flash and Mistral 5 weights for
// antirez/ds4, which runs other model families too; those take the backend
// by hand. Auto-detect keys on:
//
//   - the repo name itself ("antirez/deepseek-v4-gguf" anywhere in URI)
//   - the canonical filename pattern "DeepSeek-V4-Flash-*.gguf"
//   - antirez's Mistral 5 repos ("antirez/mistral-5-nano-gguf" and
//     "antirez/mistral-5-flash-gguf") and the filename pattern
//     "NemoChonk-*-Preview-*.gguf"
//
// Must register BEFORE LlamaCPPImporter - both match .gguf, but ds4 is
// more specific and first-match-wins.
type DS4Importer struct{}

func (i *DS4Importer) Name() string      { return "ds4" }
func (i *DS4Importer) Modality() string  { return "text" }
func (i *DS4Importer) AutoDetects() bool { return true }

var ds4Mistral5Repos = []string{
	"antirez/mistral-5-nano-gguf",
	"antirez/mistral-5-flash-gguf",
}

// isDeepSeekV4File reports whether base is a DeepSeek V4 Flash GGUF name.
func isDeepSeekV4File(base string) bool {
	base = strings.ToLower(base)
	return strings.HasPrefix(base, "deepseek-v4-flash-") && strings.HasSuffix(base, ".gguf")
}

// isMistral5File reports whether base is a NemoChonk preview GGUF name.
func isMistral5File(base string) bool {
	base = strings.ToLower(base)
	return strings.HasPrefix(base, "nemochonk-") && strings.Contains(base, "-preview-") && strings.HasSuffix(base, ".gguf")
}

func isDS4File(base string) bool {
	return isDeepSeekV4File(base) || isMistral5File(base)
}

func (i *DS4Importer) Match(details Details) bool {
	preferences, err := details.Preferences.MarshalJSON()
	if err != nil {
		return false
	}
	preferencesMap := make(map[string]any)
	if len(preferences) > 0 {
		_ = json.Unmarshal(preferences, &preferencesMap)
	}

	if b, ok := preferencesMap["backend"].(string); ok && b == "ds4" {
		return true
	}

	if strings.Contains(details.URI, "antirez/deepseek-v4-gguf") {
		return true
	}

	for _, repo := range ds4Mistral5Repos {
		if strings.Contains(details.URI, repo) {
			return true
		}
	}

	if isDS4File(filepath.Base(details.URI)) {
		return true
	}

	if details.HuggingFace != nil {
		for _, file := range details.HuggingFace.Files {
			if isDS4File(filepath.Base(file.Path)) {
				return true
			}
		}
	}

	return false
}

func (i *DS4Importer) Import(details Details) (gallery.ModelConfig, error) {
	preferences, err := details.Preferences.MarshalJSON()
	if err != nil {
		return gallery.ModelConfig{}, err
	}
	preferencesMap := make(map[string]any)
	if len(preferences) > 0 {
		_ = json.Unmarshal(preferences, &preferencesMap)
	}

	name, ok := preferencesMap["name"].(string)
	if !ok {
		name = filepath.Base(details.URI)
		name = strings.TrimSuffix(name, ".gguf")
	}
	// Decided after the file is picked, since a repository holds one family.
	description, hasDescription := preferencesMap["description"].(string)

	// The file to fetch: derive from the URI.
	selectedURI := details.URI
	uriFilename, _ := downloader.URI(details.URI).FilenameFromUrl()
	if !strings.HasSuffix(strings.ToLower(uriFilename), ".gguf") {
		if details.HuggingFace == nil {
			return gallery.ModelConfig{}, fmt.Errorf("cannot select a compatible GGUF from repository %q without HuggingFace file metadata", details.URI)
		}

		quantizations, _ := preferencesMap["quantizations"].(string)
		var compatible []hfapi.ModelFile
		for _, file := range details.HuggingFace.Files {
			if isDS4File(filepath.Base(file.Path)) {
				compatible = append(compatible, file)
			}
		}
		if len(compatible) == 0 {
			return gallery.ModelConfig{}, fmt.Errorf("no compatible GGUF found in repository %q", details.URI)
		}

		selected := compatible[0].URL
		// For Mistral 5 antirez recommends the -MXFP4.gguf file, the format
		// Mistral ships; the first file in a listing is a 2-bit one he
		// advises against.
		for _, file := range compatible {
			if isMistral5File(filepath.Base(file.Path)) && strings.HasSuffix(strings.ToLower(file.Path), "-mxfp4.gguf") {
				selected = file.URL
				break
			}
		}
		if quantizations != "" {
			selected = compatible[len(compatible)-1].URL
			matched := false
			for _, quantization := range strings.Split(quantizations, ",") {
				quantization = strings.ToLower(strings.TrimSpace(quantization))
				for _, file := range compatible {
					base := strings.ToLower(filepath.Base(file.Path))
					if quantTokenMatches(base, quantization) {
						selected = file.URL
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
		}
		selectedURI = selected
	}

	// DeepSeek V4 is stored as "ds4flash.gguf", ds4's own CLI default, so
	// the model runs without extra config. Mistral 5 keeps its file name.
	selectedFilename, _ := downloader.URI(selectedURI).FilenameFromUrl()
	localFilename := "ds4flash.gguf"
	if isMistral5File(selectedFilename) {
		localFilename = selectedFilename
	}
	if !hasDescription {
		if localFilename == "ds4flash.gguf" {
			description = "DeepSeek V4 Flash - antirez/ds4 backend"
		} else {
			description = "Mistral 5 - antirez/ds4 backend"
		}
	}

	modelConfig := config.ModelConfig{
		Name:                name,
		Description:         description,
		KnownUsecaseStrings: []string{config.UsecaseChat},
		Backend:             "ds4",
		PredictionOptions: schema.PredictionOptions{
			BasicModelRequest: schema.BasicModelRequest{
				Model: localFilename,
			},
		},
		TemplateConfig: config.TemplateConfig{
			UseTokenizerTemplate: true,
		},
		FunctionsConfig: functions.FunctionsConfig{
			GrammarConfig: functions.GrammarConfig{NoGrammar: true},
			// ds4-server parses the tool calls and ds4 returns them as
			// OpenAI-shape tool_calls in ChatDelta; the Go-side regex
			// fallback should NOT fire.
			AutomaticToolParsingFallback: false,
		},
	}

	cfg := gallery.ModelConfig{
		Name:        name,
		Description: description,
	}

	uri := downloader.URI(selectedURI)
	cfg.Files = append(cfg.Files, gallery.File{
		Filename: localFilename,
		URI:      string(uri),
	})

	out, err := yaml.Marshal(modelConfig)
	if err != nil {
		return gallery.ModelConfig{}, err
	}
	cfg.ConfigFile = string(out)
	return cfg, nil
}
