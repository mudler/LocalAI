package main

// Mistral 5 NemoChonk-Nano-95B-A7B (95.2B total, 6.7B active, Tekken v15). Strata
// runs it on its own engine program, strata-nemochonk. Facts this file relies on
// come from the Strata sources at the pinned commit (terminal/serve/nemochonk_kind.py,
// nemochonk_images.py, engine/src/nemochonk/ncx/ncx_serve.inc and ncx_main.cu,
// terminal/strata_control/nemochonk_family.py). Nothing here was run against a
// real engine binary (see the README, "NemoChonk"); each claim below names the
// source line it rests on, and pictures are gated on what the engine prints.
//
//   - strata-nemochonk speaks the same `--serve` line protocol as the other
//     engines (GEN, T, DONE, STOP, QUIT) and takes and returns token ids. The
//     chat template, the Tekken v15 tokenizer, the reasoning effort and the
//     tool-call spelling are on this side. READY reads `READY <ctx> stop hold`.
//   - The engine that runs the Strata `.strata` packs and the official ISTA-DASLab
//     GSQ-RCO GGUF builds is the unified one ("ncx"; nemochonk_kind._is_ncx_model).
//     Its INFO line reads `INFO engine=ncx-serve-0 ... mtp=0|1 images=0|1 ...`.
//     A community GGUF or safetensors folder runs on an older engine (nc_main,
//     INFO engine=strata-nemochonk-serve-0) that reads pictures only over its
//     HTTP route; this backend makes no claim about that path.
//   - The model is one file (`NemoChonk-Nano-95B-A7B-Preview-GSQ-RCO-IQ3_S.gguf`
//     ..., or a `.strata` pack), started with `--model <file> --ctx <n>`. Beside it
//     sit the DMTP5 drafter pack (`--dmtp5`) and the Vision pack (`--vision`,
//     `--vision-mode cpu|gpu`). The engine prints INFO mtp= and images=; a missing
//     file means the model starts without that feature.
//   - The tokenizer is the model's own `tokenizer.json` (a Hugging Face file, the
//     Tekken v15 split, 260,888 merges) with its `chat_template.jinja`, in a
//     folder next to the model (Strata keeps it in `tokenizer/` of
//     strata-engine/NemoChonk-Nano-95B-A7B-Preview-Strata). The engine has no
//     --export-tokenizer; the helper reads the folder (nemochonk_tokenizer.load_hf).
//   - Pictures: one `image=<path>` GEN key per picture (ncx_serve.inc), only when
//     INFO says images=1; without it the engine answers ERR images_not_enabled.
//     The engine wants the prompt to hold one [IMG] (id 10) per merged-grid cell
//     of each picture, gh rows of gw x [IMG] and an [IMG_BREAK] (id 12), the last
//     one [IMG_END] (id 13); the chat template writes ONE [IMG] per picture and
//     nemochonk_images.expand widens it. That rule is for the engines whose INFO
//     engine= starts with ncx (CUDA, HIP) or ncsy (SYCL); ncsy prints images=0 at
//     the pinned commit, so in effect pictures are ncx only. The Metal engine has
//     no pictures.
//   - The engine takes temperature, top_p, min_p, top_k, seed, prefill=1 and
//     predict=<ids>; it ignores any other key without an error. It has no
//     logprobs, no logit bias and no repetition, frequency or presence penalty
//     (Strata's own server refuses all of them, and the model card says never to
//     use a repetition penalty). This backend refuses them too instead of
//     accepting a request and ignoring its setting. Without a temperature the
//     engine decodes greedily; the model card's sampling is temperature 1.0,
//     top_p 1.0, min_p 0.005, which the gallery entries set.

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mudler/xlog"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

const (
	// nemochonkDefaultContext is the context the model starts with when the
	// model config names none. Strata's own default is 131072; the KV cache
	// grows with the context, so the backend default stays small.
	nemochonkDefaultContext = 32768

	// nemochonkImageText is what the chat template writes for each picture: one
	// [IMG] (id 10), widened to the picture's grid before the request is sent.
	nemochonkImageText = "[IMG]"

	nemochonkTokenizerFile = "tokenizer.json"
	nemochonkTemplateFile  = "chat_template.jinja"
)

// nemochonkEOSTexts is the token that ends a NemoChonk reply: </s> (id 2).
var nemochonkEOSTexts = []string{"</s>"}

// defaultNemochonkEOSIDs is that token's id, for a tokenizer that cannot name it.
var defaultNemochonkEOSIDs = []int{2}

// Files Strata publishes beside the model.
const (
	nemochonkDrafterFile = "NemoChonk-Nano-95B-A7B-DMTP5.strata"
	nemochonkVisionFile  = "NemoChonk-Nano-95B-A7B-Vision.strata"
)

var (
	nemochonkKVChoices         = []string{"bf16", "q8_0", "q4_0"}
	nemochonkVisionModeChoices = []string{"auto", "cpu", "gpu"}
)

// nemochonkConfig is what the NemoChonk family needs beyond the shared load options.
type nemochonkConfig struct {
	native    string // the model file, a .gguf or a .strata pack
	tokenizer string // the folder with tokenizer.json and chat_template.jinja
	drafter   string // the DMTP5 pack, or empty
	vision    string // the Vision pack, or empty

	kv         string // --kv, or empty for the engine's own choice
	visionMode string // --vision-mode, or empty
	gpus       int    // --gpus, or 0
	ramGiB     string // --ram-gib, or empty
	vramGiB    string // --vram-gib, or empty
	reserveMiB string // --vram-reserve-mib, or empty

	// What the engine said about itself in its INFO line (set once it is
	// ready): its name, and whether it reads pictures.
	engineName string
	images     bool
}

// useVision tells whether the model was started with a Vision pack.
func (n *nemochonkConfig) useVision() bool { return n != nil && n.vision != "" }

// applyInfo records the facts the engine printed before READY and returns notes
// for the log. Pictures are allowed only when the engine says images=1 and is
// one of the engines whose picture prompt this backend lays out (ncx).
func (n *nemochonkConfig) applyInfo(info map[string]string) []string {
	n.engineName = info["engine"]
	n.images = info["images"] == "1" && nemochonkExpandsInServe(info["engine"])
	var notes []string
	switch {
	case n.vision == "":
	case info["images"] != "1":
		notes = append(notes, "the engine did not report images=1 with the Vision pack given, so pictures are refused (engine "+strconv.Quote(info["engine"])+")")
	case !nemochonkExpandsInServe(info["engine"]):
		notes = append(notes, "the engine reports images=1 but is not an ncx engine, whose picture prompt this backend knows, so pictures are refused (engine "+strconv.Quote(info["engine"])+")")
	}
	if n.vision == "" && info["images"] == "1" {
		notes = append(notes, "the engine reports images=1 but no Vision pack was given to it")
	}
	return notes
}

// nemochonkExpandsInServe is nemochonk_images.expands_in_serve: the ncx (CUDA,
// HIP) and ncsy (SYCL) engines want every grid cell's [IMG] in the prompt.
func nemochonkExpandsInServe(engine string) bool {
	return strings.HasPrefix(engine, "ncx") || strings.HasPrefix(engine, "ncsy")
}

// parseNemochonk reads the options of a NemoChonk model. It finds no pack: the
// model is the file named by native, looked up in the model directory.
func parseNemochonk(c loadConfig, kv map[string]string, opts *pb.ModelOptions) (loadConfig, error) {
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
		c.ctxSize = nemochonkDefaultContext
	}

	n := &nemochonkConfig{}
	if kv["native"] == "" {
		return c, errors.New("strata: family:nemochonk needs the native option: the model file, for example native:NemoChonk-Nano-95B-A7B-Preview-GSQ-RCO-IQ3_S.gguf")
	}
	native, err := resolve(kv["native"], dirs...)
	if err != nil {
		return c, fmt.Errorf("strata: native option: %w", err)
	}
	if ext := strings.ToLower(filepath.Ext(native)); ext != ".gguf" && ext != ".strata" {
		return c, fmt.Errorf("strata: native option: %s is neither a GGUF file nor a .strata pack", filepath.Base(native))
	}
	n.native = native
	// The other files sit next to the model file, or in the model directory.
	near := append([]string{filepath.Dir(native)}, dirs...)

	// The tokenizer folder: the tokenizer_dir option, else tokenizer/ beside the model.
	tokDirs := make([]string, 0, len(near))
	for _, d := range near {
		tokDirs = append(tokDirs, filepath.Join(d, "tokenizer"), d)
	}
	if v := kv["tokenizer_dir"]; v != "" {
		tokDirs = []string{v}
		if !filepath.IsAbs(v) {
			tokDirs = nil
			for _, d := range near {
				tokDirs = append(tokDirs, filepath.Join(d, v))
			}
		}
	}
	for _, d := range tokDirs {
		if fileExists(filepath.Join(d, nemochonkTokenizerFile)) && fileExists(filepath.Join(d, nemochonkTemplateFile)) {
			n.tokenizer = d
			break
		}
	}
	if n.tokenizer == "" {
		return c, fmt.Errorf("strata: no NemoChonk tokenizer: %s and %s must sit in a tokenizer/ folder next to the model (or in the folder the tokenizer_dir option names)", nemochonkTokenizerFile, nemochonkTemplateFile)
	}
	c.pack = n.tokenizer

	switch v := kv["drafter"]; v {
	case "off":
	case "", "auto", "dmtp5":
		n.drafter = firstFile([]string{nemochonkDrafterFile}, near)
		if n.drafter == "" {
			xlog.Info("strata: no DMTP5 drafter pack next to the model, so it starts without speculative decoding", "file", nemochonkDrafterFile)
		}
	default:
		p, rerr := resolve(v, near...)
		if rerr != nil {
			return c, fmt.Errorf("strata: drafter option (off, auto or a file name): %w", rerr)
		}
		n.drafter = p
	}

	switch v := kv["vision"]; v {
	case "off":
	case "", "on":
		n.vision = firstFile([]string{nemochonkVisionFile}, near)
		if n.vision == "" && v == "on" {
			return c, fmt.Errorf("strata: vision is on but the Vision pack is missing (looked for %s in %s)", nemochonkVisionFile, strings.Join(near, ", "))
		}
	default:
		p, rerr := resolve(v, near...)
		if rerr != nil {
			return c, fmt.Errorf("strata: vision option (on, off or a file name): %w", rerr)
		}
		n.vision = p
	}

	if v := kv["kv"]; v != "" {
		if err := oneOf("kv", v, nemochonkKVChoices); err != nil {
			return c, err
		}
		n.kv = v
	}
	if v := kv["vision_mode"]; v != "" {
		if err := oneOf("vision_mode", v, nemochonkVisionModeChoices); err != nil {
			return c, err
		}
		n.visionMode = v
	}
	if v := kv["gpus"]; v != "" {
		g, err := strconv.Atoi(v)
		if err != nil || g < 1 || g > 2 {
			return c, fmt.Errorf("strata: gpus option %q must be 1 or 2 (the engine drives one or two cards)", v)
		}
		n.gpus = g
	}
	for _, o := range []struct {
		name string
		dst  *string
	}{{"ram_gib", &n.ramGiB}, {"vram_gib", &n.vramGiB}, {"vram_reserve_mib", &n.reserveMiB}} {
		if v := kv[o.name]; v != "" {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f <= 0 || math.IsInf(f, 0) || math.IsNaN(f) {
				return c, fmt.Errorf("strata: %s option %q must be a number above 0", o.name, v)
			}
			*o.dst = v
		}
	}

	c.setEngineFamily(familyNemochonk)

	c.nemochonk = n
	return c, nil
}

// nemochonkEngineArgs is the command line before --serve. Engine arguments given
// by the user come last so they can override what the options chose.
func (c loadConfig) nemochonkEngineArgs() []string {
	n := c.nemochonk
	args := []string{"--model", n.native, "--ctx", strconv.Itoa(c.ctxSize)}
	if n.drafter != "" && !hasFlag(c.extraArgs, "--dmtp5") {
		args = append(args, "--dmtp5", n.drafter)
	}
	if n.vision != "" && !hasFlag(c.extraArgs, "--vision") {
		args = append(args, "--vision", n.vision)
		if n.visionMode != "" {
			args = append(args, "--vision-mode", n.visionMode)
		}
	}
	if n.kv != "" {
		args = append(args, "--kv", n.kv)
	}
	if n.gpus > 0 {
		args = append(args, "--gpus", strconv.Itoa(n.gpus))
	}
	if n.ramGiB != "" {
		args = append(args, "--ram-gib", n.ramGiB)
	}
	if n.vramGiB != "" {
		args = append(args, "--vram-gib", n.vramGiB)
	}
	if n.reserveMiB != "" {
		args = append(args, "--vram-reserve-mib", n.reserveMiB)
	}
	return append(args, c.extraArgs...)
}

// nemochonkRefusePenalties refuses the sampling penalties: the engine has no key
// for them and ignores what it does not know, so a request that sets one would be
// answered without it.
func nemochonkRefusePenalties(opts *pb.PredictOptions) error {
	if p := opts.GetPenalty(); p > 0 && p != 1 {
		return errors.New("strata: repetition_penalty is not supported by the NemoChonk engine (the model card: never use one, it crushes the structural tokens)")
	}
	if opts.GetFrequencyPenalty() != 0 {
		return errors.New("strata: frequency_penalty is not supported by the NemoChonk engine")
	}
	if opts.GetPresencePenalty() != 0 {
		return errors.New("strata: presence_penalty is not supported by the NemoChonk engine")
	}
	return nil
}

// --- pictures ----------------------------------------------------------------

// imageExpander is what a tokenizer needs to offer for a family whose prompt holds
// one placeholder per grid cell of each picture (NemoChonk on the ncx engine).
type imageExpander interface {
	// ExpandImages widens each [IMG] of the prompt to the picture's whole grid.
	// files are the picture files the engine will read, in prompt order.
	ExpandImages(ids []int, files []string) ([]int, error)
}

// nemochonkImageKeys writes each picture to a file the engine can read (PNG, JPEG,
// BMP and GIF as they are, WebP as PNG: the engine's stb_image reader has no WebP)
// and returns the GEN keys that name them and the files, in prompt order.
func nemochonkImageKeys(sources []string) (keys, files []string, release func(), err error) {
	keys, release, err = directImageKeys("strata-nemochonk-images-", sources)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, k := range keys {
		files = append(files, decodeHy4Path(strings.TrimPrefix(k, "image=")))
	}
	return keys, files, release, nil
}

// decodeHy4Path undoes encodeHy4Path.
func decodeHy4Path(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "%20", " "), "%25", "%")
}
