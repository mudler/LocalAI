package importers

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/downloader"
	hfapi "github.com/mudler/LocalAI/pkg/huggingface-api"
	"go.yaml.in/yaml/v2"
)

var _ Importer = &TinyASRImporter{}

const (
	// tinyASRVadURI is the Silero VAD the loader needs, for imports of a single
	// pack that come without a repository listing.
	tinyASRVadURI = "huggingface://TelegramMessenger/TinyASR/models/silero_vad.onnx.gz"
	// tinyASRDefaultPack is picked from a repository when no language is asked for.
	tinyASRDefaultPack = "en-es-it-pt"
)

// TinyASRImporter recognises TinyASR recognizer packs (.tzf, .tzf.gz), a
// format no other backend reads. preferences.backend="tinyasr" forces it.
type TinyASRImporter struct{}

func (i *TinyASRImporter) Name() string      { return "tinyasr" }
func (i *TinyASRImporter) Modality() string  { return "asr" }
func (i *TinyASRImporter) AutoDetects() bool { return true }

func isTinyASRPack(name string) bool {
	name = strings.ToLower(name)
	return strings.HasSuffix(name, ".tzf") || strings.HasSuffix(name, ".tzf.gz")
}

func tinyASRPackName(file string) string {
	name, _, _ := strings.Cut(path.Base(file), ".tzf")
	return name
}

func tinyASRPacks(details Details) []hfapi.ModelFile {
	if details.HuggingFace == nil {
		return nil
	}
	var packs []hfapi.ModelFile
	for _, f := range details.HuggingFace.Files {
		if isTinyASRPack(f.Path) {
			packs = append(packs, f)
		}
	}
	slices.SortFunc(packs, func(a, b hfapi.ModelFile) int { return strings.Compare(a.Path, b.Path) })
	return packs
}

func (i *TinyASRImporter) Match(details Details) bool {
	var prefs map[string]any
	if len(details.Preferences) > 0 && json.Unmarshal(details.Preferences, &prefs) != nil {
		return false
	}
	if b, ok := prefs["backend"].(string); ok && b != "" {
		return b == "tinyasr"
	}
	return isTinyASRPack(details.URI) || len(tinyASRPacks(details)) > 0
}

func (i *TinyASRImporter) Import(details Details) (gallery.ModelConfig, error) {
	var prefs map[string]any
	if len(details.Preferences) > 0 {
		if err := json.Unmarshal(details.Preferences, &prefs); err != nil {
			return gallery.ModelConfig{}, err
		}
	}
	language, _ := prefs["language"].(string)

	var pack, vad gallery.File
	if isTinyASRPack(details.URI) {
		pack = gallery.File{URI: details.URI, Filename: path.Base(details.URI)}
		vad = gallery.File{URI: tinyASRVadURI}
		if !downloader.URI(details.URI).LooksLikeURL() {
			// A local path: there is nothing to download.
			pack = gallery.File{Filename: details.URI}
		}
	} else {
		packs := tinyASRPacks(details)
		if len(packs) == 0 {
			return gallery.ModelConfig{}, fmt.Errorf("tinyasr: no .tzf pack found in %s", details.URI)
		}
		chosen := packs[0]
		for _, f := range packs {
			if tinyASRPackName(f.Path) == tinyASRDefaultPack {
				chosen = f
			}
		}
		// Pack names list their languages: "en-ru-uk".
		if base, _, _ := strings.Cut(strings.ToLower(language), "-"); base != "" {
			if k := slices.IndexFunc(packs, func(f hfapi.ModelFile) bool {
				return slices.Contains(strings.Split(tinyASRPackName(f.Path), "-"), base)
			}); k >= 0 {
				chosen = packs[k]
			}
		}
		pack = gallery.File{URI: chosen.URL, Filename: path.Base(chosen.Path), SHA256: chosen.SHA256}
		vad = gallery.File{URI: tinyASRVadURI}
		for _, f := range details.HuggingFace.Files {
			if path.Base(f.Path) == "silero_vad.onnx.gz" {
				vad = gallery.File{URI: f.URL, SHA256: f.SHA256}
			}
		}
	}

	name, ok := prefs["name"].(string)
	if !ok {
		name = "tinyasr-" + tinyASRPackName(pack.Filename)
	}
	description, ok := prefs["description"].(string)
	if !ok {
		description = "TinyASR speech recognition (GPL-3.0-or-later), imported from " + details.URI
	}

	modelFile := pack.Filename
	var files []gallery.File
	if pack.URI != "" {
		modelFile = path.Join("tinyasr", pack.Filename)
		pack.Filename = modelFile
		vad.Filename = "tinyasr/silero_vad.onnx.gz"
		files = []gallery.File{pack, vad}
	}
	modelConfig := config.ModelConfig{
		Name:                name,
		Description:         description,
		Backend:             "tinyasr",
		KnownUsecaseStrings: []string{config.UsecaseTranscript},
		PredictionOptions: schema.PredictionOptions{
			BasicModelRequest: schema.BasicModelRequest{Model: modelFile},
		},
	}
	// TinyASR never detects the language, so requests must name one unless
	// the config does.
	if language != "" {
		modelConfig.Options = []string{"language:" + language}
	}

	data, err := yaml.Marshal(modelConfig)
	if err != nil {
		return gallery.ModelConfig{}, err
	}
	return gallery.ModelConfig{
		Name:        name,
		Description: description,
		Files:       files,
		ConfigFile:  string(data),
	}, nil
}
