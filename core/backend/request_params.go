package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/promptmarkers"
)

// ErrInvalidRequestParam reports an entry of a request's params that a client
// may not set.
var ErrInvalidRequestParam = errors.New("invalid params")

// fileParams are the params that some backend opens as a file or loads as a
// model, and whose name does not end in one of fileParamSuffixes. The value is
// what to do instead, if there is a request field for the file.
var fileParams = map[string]string{
	"ref_image":             `use the "ref_images" field of the request`,
	"ref_video":             `use the "ref_videos" field of the request`,
	"src":                   "",
	"video":                 "",
	"reference_audio":       "",
	"voice_samples":         `use the "voice" field of the request`,
	"source_audio":          "",
	"continuation_audio":    "",
	"target_voice":          "",
	"prosody_ref":           "",
	"style_ref":             "",
	"speaker_probabilities": "",
	// JSON whose entries name audio files.
	"multi_reference_cond": `use the "voice" field of the request`,
	"references":           `use the "voice" field of the request`,
	"pronunciations":       "",
	"previous_takes":       "",
	// Weights and libraries.
	"lora":        "",
	"ar_lora":     "",
	"nar_lora":    "",
	"lora_root":   "",
	"exec_plan":   "",
	"g2p_library": "",
	"path":        "",
	"file":        "",
	"dir":         "",
	"repo":        "",
}

var fileParamSuffixes = []string{"_path", "_file", "_dir", "_repo", "_gguf"}

// textParams hold free text, such as a transcript, lyrics or a score. A backend
// never opens them, so their value is not checked. Every key that ends in _text
// is free text too. A name cannot be in fileParams as well.
var textParams = []string{
	"text", "prompt", "negative_prompt", "system_prompt", "instruct", "instruction", "instructions",
	"style", "tags", "caption", "description", "lyrics", "abc", "phonemes",
	"context", "context_info", "glossary", "hotwords", "keywords", "question", "questions", "criteria",
}

// CheckRequestParams refuses the params of a request that name a file or a
// repository. Backends receive params as they are and run with the rights of
// the server, so such a value could read or write any file, for an
// administrator as well as for a user. Media has its own request fields, which
// the server stages. Call it on the params of the client, before the server
// adds its own.
func CheckRequestParams(params map[string]string) error {
	for key, value := range params {
		// audio-cpp also reads "<family>.<option>".
		name := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(key)), "-", "_")
		name = name[strings.LastIndex(name, ".")+1:]

		advice, isFile := fileParams[name]
		if isFile || slices.ContainsFunc(fileParamSuffixes, func(s string) bool { return strings.HasSuffix(name, s) }) {
			if advice != "" {
				return fmt.Errorf("%w: %q is not accepted, %s", ErrInvalidRequestParam, key, advice)
			}
			return fmt.Errorf("%w: %q is not accepted, because it names a file", ErrInvalidRequestParam, key)
		}
		if slices.Contains(textParams, name) || strings.HasSuffix(name, "_text") {
			continue
		}
		if namesPath(value) {
			return fmt.Errorf("%w: the value of %q cannot be an absolute path or contain \"..\"", ErrInvalidRequestParam, key)
		}
	}
	return nil
}

// namesPath reports whether value, or one entry of a list in value, is an
// absolute path, a home or file: reference, or has a ".." segment.
func namesPath(value string) bool {
	if strings.ContainsRune(value, 0) {
		return true
	}
	// An escape in JSON can hide a character from the checks below.
	var decoded any
	if strings.Contains(value, `\u`) && json.Unmarshal([]byte(value), &decoded) == nil {
		if plain, err := json.Marshal(decoded); err == nil {
			value = string(plain)
		}
	}
	entries := strings.FieldsFunc(value, func(r rune) bool {
		return strings.ContainsRune(" \t\r\n,;|=\"'[]{}()", r)
	})
	return slices.ContainsFunc(entries, func(entry string) bool {
		entry = strings.ReplaceAll(entry, `\`, "/")
		drive := len(entry) > 2 && entry[1] == ':' && entry[2] == '/'
		return strings.HasPrefix(entry, "/") || strings.HasPrefix(entry, "~") || drive ||
			strings.HasPrefix(strings.ToLower(entry), "file:") ||
			slices.Contains(strings.Split(entry, "/"), "..")
	})
}

// checkPromptMarkers refuses a prompt with a marker that names a file outside
// the model directory. The backend repeats the check: in a cluster it reads its
// own disk, not this one.
func checkPromptMarkers(cfg config.ModelConfig, appConfig *config.ApplicationConfig, prompts ...string) error {
	models := ""
	if appConfig != nil && appConfig.SystemState != nil {
		models = appConfig.SystemState.Model.ModelsPath
	}
	rules := promptmarkers.Rules{Roots: []string{models}}
	// An empty name selects stablediffusion-ggml for images and video.
	if cfg.Backend == "" || strings.Contains(cfg.Backend, "stablediffusion") {
		rules.RefuseFiles = true
		rules.LoraDir = models
	}
	for _, option := range cfg.Options {
		name, dir, _ := strings.Cut(option, ":")
		if dir = strings.TrimSpace(dir); dir == "" || name != "lora_dir" && name != "video_lora_dir" {
			continue
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(models, dir)
		}
		rules.LoraDir = dir
	}
	for _, prompt := range prompts {
		if err := rules.Check(prompt); err != nil {
			return err
		}
	}
	return nil
}
