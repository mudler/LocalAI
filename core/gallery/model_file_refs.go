package gallery

import (
	"path/filepath"
	"strings"

	lconfig "github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/downloader"
	"github.com/mudler/LocalAI/pkg/utils"
)

// configFileNames returns every file name below the models directory that a
// model configuration names: the weights, the projector, a draft model, the
// LoRA adapters and base, the prompt cache, the diffusers files, the TTS voice
// and audio files, the files the config downloads, the reference audio of the
// voice recognition and the PII term files. A URL gives the file name it is
// downloaded to.
//
// A delete keeps a file that any other model names, whether or not that model
// declares it for download: a draft model or an adapter is a file the other
// model needs to load. Add a field here when a model configuration gets a new
// field that names a file.
func configFileNames(c *lconfig.ModelConfig) []string {
	raw := []string{
		c.ModelFileName(),
		c.MMProjFileName(),
		c.DraftModel,
		c.LoraAdapter,
		c.LoraBase,
		c.PromptCachePath,
		c.Diffusers.OriginalConfigFile,
		c.Diffusers.ClipModel,
		c.Diffusers.ControlNet,
		c.TTSConfig.Voice,
		c.TTSConfig.AudioPath,
	}
	raw = append(raw, c.LoraAdapters...)
	raw = append(raw, c.PIIDetection.ProtectedTermsFiles...)
	for _, f := range c.DownloadFiles {
		raw = append(raw, f.Filename)
	}
	if v := c.Pipeline.VoiceRecognition; v != nil {
		for _, r := range v.References {
			raw = append(raw, r.Audio)
		}
	}

	var names []string
	for _, r := range raw {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if uri := downloader.URI(r); uri.LooksLikeURL() {
			f, err := uri.FilenameFromUrl()
			if err != nil || f == "" {
				continue
			}
			r = f
		}
		names = append(names, filepath.Clean(r))
	}
	return names
}

// configFilePaths returns configFileNames as full paths below modelsPath. A
// name that leaves the models directory is dropped.
func configFilePaths(c *lconfig.ModelConfig, modelsPath string) []string {
	var paths []string
	for _, n := range configFileNames(c) {
		if utils.VerifyPath(n, modelsPath) != nil {
			continue
		}
		paths = append(paths, filepath.Join(modelsPath, n))
	}
	return paths
}
