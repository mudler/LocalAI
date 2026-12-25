package main

// Meta Muse-Glimmer 1.5 30B. Strata runs it on its own engine program,
// strata-glimmer, which is neither the program that runs the Qwen models nor
// strata-hy4 or strata-inkling. Facts this file relies on (all from the Strata
// sources at the pinned commit: engine/src/glimmer/glimmer_main.cpp and
// glimmer_protocol.hpp, terminal/serve/muse_kind.py, glimmer_family.py):
//
//   - strata-glimmer speaks the same `--serve` line protocol as the other
//     engines (GEN, T, DONE, STOP, QUIT; READY <ctx> stop). The program takes
//     and returns token ids: the chat template, the tokenizer and the reasoning
//     effort are on this side. It skips a flag it does not know in serve mode
//     (one line on stderr), but the backend sends only the flags below.
//   - The model is one GGUF file: an ISTA-DASLab GSQ-RCO build
//     (`Muse-Glimmer-1.5-30B-GSQ-RCO-IQ2_XS.gguf`, `-IQ2_S`, `-IQ3_XXS`,
//     `-IQ3_S`), an Unsloth build (`Muse-Glimmer-1.5-30B-UD-Q4_K_XL.gguf`,
//     `NVFP4`, `Q8_0`, `BF16`, ...) or Meta's `INT4-Q4_K`. There is no pack
//     directory. `--model <file> --ctx <n>` is the start line.
//   - Two more files sit beside the model: Meta's DFlash-2 drafter
//     (`dflash-Muse-Glimmer-1.5-30B-Q4_K.gguf`, `--draft`) and the picture
//     reader (`mmproj-Muse-Glimmer-1.5-30B-Q8_0.gguf`, `--mmproj`). The
//     engine's INFO line names both (mtp=, images=); a missing file means the
//     model starts without that feature.
//   - `strata-glimmer --export-tokenizer <model> <dir>` writes the tokenizer
//     directory (vocab.json, merges.txt, token_type.json, tokenizer.json,
//     chat_template.jinja) from the GGUF's own metadata, with no GPU. That is
//     the directory the tokenizer helper reads, so no Python tool is needed to
//     make it. The pre-tokenizer is "llama4", which Strata's tokenizer knows.
//   - Pictures are files the engine reads itself: one `image=<path>` GEN key
//     per picture, in prompt order, and one `<|image|>` (or `<|patch|>`)
//     placeholder in the prompt per picture. PNG, JPEG, BMP and WebP are read
//     natively. There is no separate encoder program.
//   - The model writes reasoning in a `to=self` channel and a tool call to the
//     tool's own name in ATEM spelling. Strata's serve/muse_dialect.py and the
//     MuseOutputParser class in serve/frontend.py read that; the helper uses
//     them (family "muse" there). The template has no off switch for thinking:
//     reasoning_effort takes low, medium, high or xhigh.
//   - The engine does not return logprobs and takes no logit bias.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/xlog"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

const (
	// glimmerDefaultContext is the context the model starts with when the
	// model config names none. The model reads far more; the KV cache grows
	// with the context, so the default stays small.
	glimmerDefaultContext = 32768

	// glimmerImageText is what the chat template writes for each picture.
	glimmerImageText = "<|image|>"

	glimmerExportTimeout = 5 * time.Minute
)

// glimmerEOSTexts are the tokens that end a Muse-Glimmer reply: <|eot|> (the
// end of a turn) and <|end_of_text|> (the config's eos).
var glimmerEOSTexts = []string{"<|eot|>", "<|end_of_text|>"}

// defaultGlimmerEOSIDs are those two tokens' ids, for a tokenizer that cannot
// name them.
var defaultGlimmerEOSIDs = []int{200008, 200001}

// Files Strata publishes beside the models, in the order they are looked for.
// Meta's own INT4-Q4_K build has its own drafter and picture reader.
var (
	glimmerDrafterFiles = []string{
		"dflash-Muse-Glimmer-1.5-30B-Q4_K.gguf",
		"dflash-Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf",
	}
	glimmerVisionFiles = []string{
		"mmproj-Muse-Glimmer-1.5-30B-Q8_0.gguf",
		"mmproj-Muse-Glimmer-1.5-30B-BF16.gguf",
		"mmproj-Muse-Glimmer-1.5-30B-INT4.gguf",
	}
	glimmerKVChoices         = []string{"auto", "fp16", "q8_0", "q5_0", "q4_0", "q4_1", "nvfp4"}
	glimmerVisionModeChoices = []string{"auto", "cpu", "gpu"}
)

// glimmerConfig is what the Glimmer family needs beyond the shared load options.
type glimmerConfig struct {
	native  string // the model file, a .gguf
	drafter string // the DFlash-2 drafter GGUF, or empty
	vision  string // the mmproj GGUF, or empty

	kv         string // --kv, or empty for the engine's own choice
	visionMode string // --vision-mode, or empty
}

// useVision tells whether pictures can be sent: the engine only reads them
// when it was started with an mmproj file.
func (g *glimmerConfig) useVision() bool { return g != nil && g.vision != "" }

// firstFile is the first of names that exists in dirs.
func firstFile(names []string, dirs []string) string {
	for _, n := range names {
		if p, err := resolve(n, dirs...); err == nil {
			return p
		}
	}
	return ""
}

func oneOf(name, v string, choices []string) error {
	for _, c := range choices {
		if v == c {
			return nil
		}
	}
	return fmt.Errorf("strata: %s %q must be one of %s", name, v, strings.Join(choices, ", "))
}

// parseGlimmer reads the options of a Muse-Glimmer model. It finds no pack:
// the model is the file named by native, looked up in the model directory.
func parseGlimmer(c loadConfig, kv map[string]string, opts *pb.ModelOptions) (loadConfig, error) {
	dir := opts.GetModelFile()
	if dir == "" {
		dir = filepath.Join(opts.GetModelPath(), opts.GetModel())
	}
	dirs := []string{dir, opts.GetModelPath(), filepath.Dir(dir)}

	parseRuntime(&c, kv)
	if err := parseTimeouts(&c, kv); err != nil {
		return c, err
	}
	if c.ctxSize <= 0 {
		c.ctxSize = glimmerDefaultContext
	}

	g := &glimmerConfig{}
	if kv["native"] == "" {
		return c, errors.New("strata: family:glimmer needs the native option: the model file, for example native:Muse-Glimmer-1.5-30B-GSQ-RCO-IQ2_XS.gguf")
	}
	native, err := resolve(kv["native"], dirs...)
	if err != nil {
		return c, fmt.Errorf("strata: native option: %w", err)
	}
	if !strings.EqualFold(filepath.Ext(native), ".gguf") {
		return c, fmt.Errorf("strata: native option: %s is not a GGUF file (Muse-Glimmer runs from a GGUF)", filepath.Base(native))
	}
	g.native = native
	// The other files sit next to the model file, or in the model directory.
	near := append([]string{filepath.Dir(native)}, dirs...)

	switch v := kv["drafter"]; v {
	case "off":
	case "", "auto", "dflash":
		g.drafter = firstFile(glimmerDrafterFiles, near)
		if g.drafter == "" {
			xlog.Info("strata: no DFlash-2 drafter file next to the model, so it starts without speculative decoding", "file", glimmerDrafterFiles[0])
		}
	default:
		p, rerr := resolve(v, near...)
		if rerr != nil {
			return c, fmt.Errorf("strata: drafter option (off, auto or a file name): %w", rerr)
		}
		g.drafter = p
	}

	switch v := kv["vision"]; v {
	case "off":
	case "", "on":
		g.vision = firstFile(glimmerVisionFiles, near)
		if g.vision == "" && v == "on" {
			return c, fmt.Errorf("strata: vision is on but the mmproj file is missing (looked for %s in %s)", strings.Join(glimmerVisionFiles, ", "), strings.Join(near, ", "))
		}
	default:
		p, rerr := resolve(v, near...)
		if rerr != nil {
			return c, fmt.Errorf("strata: vision option (on, off or a file name): %w", rerr)
		}
		g.vision = p
	}

	if v := kv["kv"]; v != "" {
		if err := oneOf("kv", v, glimmerKVChoices); err != nil {
			return c, err
		}
		g.kv = v
	}
	if v := kv["vision_mode"]; v != "" {
		if err := oneOf("vision_mode", v, glimmerVisionModeChoices); err != nil {
			return c, err
		}
		g.visionMode = v
	}

	// The launcher picks the engine package by this variable; a user who runs
	// strata-glimmer directly through engine_path is not affected by it.
	hasFamily := false
	for _, e := range c.env {
		hasFamily = hasFamily || strings.HasPrefix(e, engineFamilyEnv+"=")
	}
	if !hasFamily {
		c.env = append(c.env, engineFamilyEnv+"="+familyGlimmer)
	}

	c.glimmer = g
	return c, nil
}

// glimmerEngineArgs is the command line before --serve. Engine arguments
// given by the user come last so they can override what the options chose.
func (c loadConfig) glimmerEngineArgs() []string {
	g := c.glimmer
	args := []string{"--model", g.native, "--ctx", strconv.Itoa(c.ctxSize)}
	if g.drafter != "" && !hasFlag(c.extraArgs, "--draft") {
		args = append(args, "--draft", g.drafter)
	}
	if g.vision != "" && !hasFlag(c.extraArgs, "--mmproj") {
		args = append(args, "--mmproj", g.vision)
	}
	if g.kv != "" {
		args = append(args, "--kv", g.kv)
	}
	if g.visionMode != "" && g.vision != "" {
		args = append(args, "--vision-mode", g.visionMode)
	}
	return append(args, c.extraArgs...)
}

// --- tokenizer ---------------------------------------------------------------

// glimmerPackDir is where the tokenizer of a model file is kept: next to it,
// named after it, so models that share a directory do not share a tokenizer.
func glimmerPackDir(native string) string {
	return hy4PackDir(native)
}

var glimmerTokenizerFiles = hy4TokenizerFiles

// glimmerStamp says which file a tokenizer directory was made from: its name
// and size. A replaced model file makes the directory stale.
func glimmerStamp(native string) (string, error) {
	return hy4Stamp(native)
}

func glimmerTokenizerComplete(pack, stamp string) bool {
	for _, f := range glimmerTokenizerFiles {
		if !fileExists(filepath.Join(pack, "tokenizer", f)) {
			return false
		}
	}
	b, err := os.ReadFile(filepath.Join(pack, "source.txt")) // #nosec G304 -- a file this backend wrote next to the model
	return err == nil && string(b) == stamp
}

// glimmerTokenizerJob asks for the tokenizer directory of one model file.
type glimmerTokenizerJob struct {
	native  string
	pack    string // the directory that gets a tokenizer/ subdirectory
	engine  string // the engine program (or the launcher in front of it)
	env     []string
	timeout time.Duration
}

// prepareGlimmerTokenizer makes the tokenizer directory with the engine's own
// --export-tokenizer when it is not there yet. It builds in a staging
// directory that is renamed when it is done, so a stop part-way leaves nothing
// that looks finished.
func prepareGlimmerTokenizer(j glimmerTokenizerJob) error {
	stamp, err := glimmerStamp(j.native)
	if err != nil {
		return err
	}
	if glimmerTokenizerComplete(j.pack, stamp) {
		return nil
	}
	stage := j.pack + ".partial"
	if err := os.RemoveAll(stage); err != nil { // an earlier stop; only this backend makes this name
		return err
	}
	if err := os.MkdirAll(stage, 0o750); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(stage)
		}
	}()

	timeout := j.timeout
	if timeout <= 0 {
		timeout = glimmerExportTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, j.engine, "--export-tokenizer", j.native, filepath.Join(stage, "tokenizer")) // #nosec G204 -- absolute regular file from the engine_path option, arguments built here, no shell
	cmd.Env = append(os.Environ(), j.env...)
	setChildAttrs(cmd)
	var tail bytes.Buffer
	cmd.Stdout, cmd.Stderr = &tail, &tail
	xlog.Info("strata: making the Muse-Glimmer tokenizer (first load only)", "model", filepath.Base(j.native))
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s --export-tokenizer failed: %w\n%s", filepath.Base(j.engine), err, lastLines(tail.String(), 20))
	}
	if err := os.WriteFile(filepath.Join(stage, "source.txt"), []byte(stamp), 0o600); err != nil {
		return err
	}
	if !glimmerTokenizerComplete(stage, stamp) {
		return fmt.Errorf("the engine ended without a finished tokenizer in %s (the GGUF has no chat template?)\n%s", stage, lastLines(tail.String(), 20))
	}
	if err := os.RemoveAll(j.pack); err != nil { // a stale one
		return err
	}
	if err := os.Rename(stage, j.pack); err != nil {
		return err
	}
	ok = true
	return nil
}

// --- pictures ----------------------------------------------------------------

// glimmerNormalizeImage passes the formats the engine reads (PNG, JPEG, BMP,
// WebP) through. GIF, which the shared normalizer passes on, is turned into a
// PNG of its first frame, and anything else the shared normalizer can read
// follows its rules.
func glimmerNormalizeImage(data []byte) ([]byte, error) {
	if bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")) {
		img, err := gif.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("the image could not be read: %w", err)
		}
		return encodePNG(img)
	}
	if len(data) > 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return data, nil // read natively by the engine
	}
	return normalizeImage(data)
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// glimmerImageKeys writes each picture to a file the engine can read and
// returns the GEN keys that name them, in prompt order.
func glimmerImageKeys(sources []string) (keys []string, release func(), err error) {
	return directImageKeysWith("strata-glimmer-images-", sources, glimmerNormalizeImage)
}
