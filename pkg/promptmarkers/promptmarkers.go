// SPDX-License-Identifier: MIT

// Package promptmarkers checks the markers that image and video backends read
// from a prompt and that name a file: <lora:name:strength>, <image:path> and
// <embedding:path>. The server checks a prompt before it loads a model, and the
// backends check it again, because each of them resolves names against its own
// disk.
package promptmarkers

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrRefused reports a prompt with a marker that a request may not use.
var ErrRefused = errors.New("invalid prompt marker")

const (
	loraMarker = "<lora:"
	// highNoise selects the high noise model of a two-stage video model.
	highNoise = "|high_noise|"
)

var (
	fileMarkers = []string{"<image:", "<embedding:"}
	// loraTag is the form that the backends cut out of the prompt.
	loraTag = regexp.MustCompile(`<lora:([^:>]+):([^>]+)>`)
	// loraExtensions are the ones that the backends add to a name.
	loraExtensions = []string{"", ".safetensors", ".gguf", ".pt", ".ckpt"}
)

// Rules is what the markers of a prompt may name.
type Rules struct {
	// LoraDir is where the backend looks up a LoRA name. When it is empty, or
	// not on this machine, only the form of the name is checked.
	LoraDir string
	// Roots are the directories that a LoRA file must be in, after links are
	// followed. LoraDir is always one of them.
	Roots []string
	// RefuseFiles refuses <image:...> and <embedding:...>, for a backend that
	// opens the path they hold.
	RefuseFiles bool
}

// Check returns an error that wraps ErrRefused when a marker of prompt names a
// file that a request may not use.
func (r Rules) Check(prompt string) error {
	// Every start of a marker counts, also one inside another marker.
	for rest := prompt; ; {
		i := strings.Index(rest, loraMarker)
		if i < 0 {
			break
		}
		rest = rest[i+len(loraMarker):]
		name := rest
		if end := strings.IndexAny(name, ":>"); end >= 0 {
			name = name[:end]
		}
		if err := r.checkLora(strings.TrimPrefix(name, highNoise)); err != nil {
			return err
		}
	}
	if !r.RefuseFiles {
		return nil
	}
	// The backend cuts out the LoRA markers first. What is left on both sides
	// of one can form a new marker.
	for _, text := range []string{prompt, loraTag.ReplaceAllString(prompt, "")} {
		for _, marker := range fileMarkers {
			if strings.Contains(text, marker) {
				return fmt.Errorf("%w: a prompt cannot contain %s...>; send images in the image fields of the request, and use an embedding by its name", ErrRefused, marker)
			}
		}
	}
	return nil
}

func (r Rules) checkLora(name string) error {
	if !filepath.IsLocal(name) && name != "" ||
		strings.ContainsAny(name, "\\\x00") ||
		strings.Contains("/"+name+"/", "/../") {
		return fmt.Errorf("%w: a LoRA must be named by its path relative to the LoRA directory of the model", ErrRefused)
	}
	if name == "" || r.LoraDir == "" {
		return nil
	}
	roots := make([]string, 0, len(r.Roots)+1)
	for _, root := range append([]string{r.LoraDir}, r.Roots...) {
		if root == "" {
			continue
		}
		if real, err := realPath(root); err == nil {
			roots = append(roots, real)
		}
	}
	for _, file := range r.candidates(name) {
		real, err := realPath(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !insideAny(real, roots) {
			return fmt.Errorf("%w: the LoRA %q is outside the model directory", ErrRefused, name)
		}
	}
	return nil
}

// candidates lists every file that a backend can open for name: the path
// itself, the path with an extension, and the files of the LoRA directory that
// have this name in any letter case.
func (r Rules) candidates(name string) []string {
	var files []string
	for _, ext := range loraExtensions {
		files = append(files, filepath.Join(r.LoraDir, name+ext))
	}
	entries, err := os.ReadDir(r.LoraDir)
	if err != nil {
		return files
	}
	for _, entry := range entries {
		file := entry.Name()
		if strings.EqualFold(file, name) || strings.EqualFold(strings.TrimSuffix(file, filepath.Ext(file)), name) {
			files = append(files, filepath.Join(r.LoraDir, file))
		}
	}
	return files
}

func realPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func insideAny(path string, roots []string) bool {
	for _, root := range roots {
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}
