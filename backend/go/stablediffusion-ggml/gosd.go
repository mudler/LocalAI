package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mudler/LocalAI/pkg/grpc/base"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/promptmarkers"
	"github.com/mudler/LocalAI/pkg/utils"
)

// genImageCancelled is the code gen_image returns when the native side stopped
// the generation because the caller went away.
const genImageCancelled = 2

// cancelRetryInterval is how often a cancelled render is asked to stop again.
const cancelRetryInterval = 50 * time.Millisecond

type SDGGML struct {
	base.SingleThread
	upscaleMu    sync.Mutex
	upscaler     uintptr
	upscale      upscaleSettings
	threads      int
	sampleMethod string
	cfgScale     float32
	customSigmas []float32
	vaeTiling    vaeTiling
	// videoPartition is "fl2va", "ref2va" or "" (unknown) for MiniMax-H3.
	videoPartition string
	// loraRules says which LoRA files a prompt may name.
	loraRules promptmarkers.Rules
}

var (
	UpscalerCreate  func(string, bool, int32, int32, string, string) uintptr
	UpscalerScale   func(uintptr) int32
	UpscalerRun     func(uintptr, string, string, int32) int32
	UpscalerDestroy func(uintptr)
	LoadModel       func(model, model_apth string, options []uintptr, threads int32, diff int) int
	GenImage        func(params uintptr, steps int, dst string, cfgScale float32, srcImage string, strength float32, maskImage string, refImages []uintptr, refImagesCount int) int
	CancelGen       func()
	GenVideo        func(params uintptr, steps int, dst string, cfgScale float32, fps int, initImage string, endImage string, refImages string, refVideos string, refAudios string) int

	TilingParamsSetEnabled       func(params uintptr, enabled bool)
	TilingParamsSetTileSizes     func(params uintptr, tileSizeX int, tileSizeY int)
	TilingParamsSetRelSizes      func(params uintptr, relSizeX float32, relSizeY float32)
	TilingParamsSetTargetOverlap func(params uintptr, targetOverlap float32)

	ImgGenParamsNew                func() uintptr
	ImgGenParamsSetPrompts         func(params uintptr, prompt string, negativePrompt string)
	ImgGenParamsSetDimensions      func(params uintptr, width int, height int)
	ImgGenParamsSetSeed            func(params uintptr, seed int64)
	ImgGenParamsSetCustomSigmas    func(params uintptr, sigmas uintptr, count int)
	ImgGenParamsGetVaeTilingParams func(params uintptr) uintptr

	VidGenParamsNew            func() uintptr
	VidGenParamsSetPrompts     func(params uintptr, prompt string, negativePrompt string)
	VidGenParamsSetDimensions  func(params uintptr, width int, height int)
	VidGenParamsSetSeed        func(params uintptr, seed int64)
	VidGenParamsSetVideoFrames func(params uintptr, n int)
)

type vaeTiling struct {
	enabled       bool
	tileSizeX     int
	tileSizeY     int
	hasTileSize   bool
	targetOverlap float32
	hasOverlap    bool
}

func parseCustomSigmas(options []string) ([]float32, error) {
	for _, op := range options {
		name, value, found := strings.Cut(op, ":")
		if name != "custom_sigmas" {
			continue
		}
		if !found {
			return nil, fmt.Errorf("custom_sigmas requires a comma-separated value")
		}

		values := strings.Split(value, ",")
		if len(values) < 2 {
			return nil, fmt.Errorf("custom_sigmas requires at least 2 values")
		}
		sigmas := make([]float32, len(values))
		for i, value := range values {
			value = strings.TrimSpace(value)
			if value == "" {
				return nil, fmt.Errorf("custom_sigmas value %d is empty", i+1)
			}
			parsed, err := strconv.ParseFloat(value, 32)
			if err != nil {
				return nil, fmt.Errorf("custom_sigmas value %d %q is not a number", i+1, value)
			}
			if math.IsNaN(parsed) || math.IsInf(parsed, 0) {
				return nil, fmt.Errorf("custom_sigmas value %d must be finite", i+1)
			}
			sigmas[i] = float32(parsed)
		}
		return sigmas, nil
	}
	return nil, nil
}

func parseVAETiling(options []string) vaeTiling {
	var t vaeTiling
	for _, op := range options {
		name, value, hasValue := strings.Cut(op, ":")
		switch name {
		case "vae_tiling":
			// A bare flag reads as "on", matching "diffusion_model". The truthy
			// spellings are the ones load_model already accepts for its own
			// bool options, so an author does not have to remember two
			// conventions.
			t.enabled = !hasValue || value == "true" || value == "1"
		case "vae_tile_size":
			if x, y, ok := parseTileSize(value); ok {
				t.tileSizeX, t.tileSizeY, t.hasTileSize = x, y, true
			}
		case "vae_tile_overlap":
			if f, err := strconv.ParseFloat(value, 32); err == nil && f >= 0 {
				t.targetOverlap, t.hasOverlap = float32(f), true
			}
		}
	}
	return t
}

// parseTileSize accepts "512" for a square tile and "512x384" for a
// rectangular one.
//
// A value it cannot make sense of is reported as absent rather than as a zero.
// The caller only calls the upstream setter when a size was given, so a typo
// leaves the library's own default in place instead of installing a degenerate
// tiling that would fail at generation time.
func parseTileSize(value string) (int, int, bool) {
	xs, ys, split := strings.Cut(value, "x")
	if !split {
		ys = xs
	}
	x, err := strconv.Atoi(xs)
	if err != nil || x <= 0 {
		return 0, 0, false
	}
	y, err := strconv.Atoi(ys)
	if err != nil || y <= 0 {
		return 0, 0, false
	}
	return x, y, true
}

// Video partitions of MiniMax-H3. The FL2VA DiT serves t2va and keyframe
// conditioning; the REF2VA DiT serves reference conditioning.
const (
	partitionFL2VA  = "fl2va"
	partitionRef2VA = "ref2va"
)

// detectVideoPartition tells the two MiniMax-H3 DiTs apart. stable-diffusion.cpp
// has no key in the weights for it, so the loaded model cannot be asked.
// Choice made here: the explicit backend option "video_partition:fl2va|ref2va"
// wins; otherwise the model file name is matched for "fl2va" or "ref2va"
// (the upstream file names are minimax_h3_fl2va-*.gguf and minimax_h3_ref2va-*.gguf).
// An unrecognised name returns "" and the guard is then not applied.
func detectVideoPartition(modelFile string, options []string) string {
	for _, op := range options {
		if name, value, ok := strings.Cut(op, ":"); ok && name == "video_partition" {
			switch v := strings.ToLower(strings.TrimSpace(value)); v {
			case partitionFL2VA, partitionRef2VA:
				return v
			}
		}
	}
	// The DiT may also be given as an option path (diffusion_model_path:...).
	candidates := []string{modelFile}
	for _, op := range options {
		if name, value, ok := strings.Cut(op, ":"); ok && name == "diffusion_model_path" {
			candidates = append(candidates, value)
		}
	}
	for _, c := range candidates {
		base := strings.ToLower(filepath.Base(c))
		switch {
		case strings.Contains(base, partitionRef2VA):
			return partitionRef2VA
		case strings.Contains(base, partitionFL2VA):
			return partitionFL2VA
		}
	}
	return ""
}

// loraRulesFor mirrors how load_model in gosd.cpp picks the LoRA directory: the
// lora_dir option, relative to the models directory, or that directory itself.
func loraRulesFor(modelPath string, options []string) promptmarkers.Rules {
	rules := promptmarkers.Rules{LoraDir: modelPath, Roots: []string{modelPath}, RefuseFiles: true}
	for _, op := range options {
		if name, dir, ok := strings.Cut(op, ":"); ok && name == "lora_dir" {
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(modelPath, dir)
			}
			rules.LoraDir = dir
		}
	}
	return rules
}

// checkPrompts refuses a prompt with a marker that names a file outside the
// model directory. gosd.cpp ignores such a marker too; the error here tells the
// caller about it.
func (sd *SDGGML) checkPrompts(prompts ...string) error {
	rules := sd.loraRules
	rules.RefuseFiles = true
	for _, prompt := range prompts {
		if err := rules.Check(prompt); err != nil {
			return status.Errorf(codes.InvalidArgument, "stablediffusion-ggml: %v", err)
		}
	}
	return nil
}

// videoReferences is every reference input of a request, from the reference
// fields and from the single audio field, in the order they are passed to
// stable-diffusion.cpp.
type videoReferences struct {
	images []string
	videos []*pb.VideoReference
	audios []string
}

func (r videoReferences) any() bool {
	return len(r.images) > 0 || len(r.videos) > 0 || len(r.audios) > 0
}

// checkVideoRequestParams refuses the params keys that name a file of this
// machine. The media of a request come in its reference fields, which the
// server stages. Unknown keys are ignored.
func checkVideoRequestParams(params map[string]string) error {
	for key, field := range map[string]string{"ref_image": "ref_images", "ref_video": "ref_videos"} {
		if strings.TrimSpace(params[key]) != "" {
			return status.Errorf(codes.InvalidArgument, "stablediffusion-ggml: params.%s is not supported, use %s", key, field)
		}
	}
	return nil
}

// gatherVideoReferences merges the repeated proto fields with the single
// `audio` field. It rejects entries the flattened hand-off to C++ cannot carry.
func gatherVideoReferences(opts *pb.GenerateVideoRequest) (videoReferences, error) {
	var refs videoReferences
	clean := func(what, v string) (string, error) {
		v = strings.TrimSpace(v)
		if v == "" {
			return "", fmt.Errorf("stablediffusion-ggml: %s is empty", what)
		}
		if strings.ContainsAny(v, "\n\x1f") {
			return "", fmt.Errorf("stablediffusion-ggml: %s contains a control character", what)
		}
		return v, nil
	}
	for i, v := range opts.GetRefImages() {
		path, err := clean(fmt.Sprintf("ref_images[%d]", i), v)
		if err != nil {
			return refs, err
		}
		refs.images = append(refs.images, path)
	}
	for i, v := range opts.GetRefVideos() {
		what := fmt.Sprintf("ref_videos[%d]", i)
		dir, err := clean(what+".frames_dir", v.GetFramesDir())
		if err != nil {
			return refs, err
		}
		if v.GetFps() < 0 {
			return refs, fmt.Errorf("stablediffusion-ggml: %s.fps must not be negative", what)
		}
		entry := &pb.VideoReference{FramesDir: dir, Fps: v.GetFps()}
		if strings.TrimSpace(v.GetAudio()) != "" {
			if entry.Audio, err = clean(what+".audio", v.GetAudio()); err != nil {
				return refs, err
			}
		}
		refs.videos = append(refs.videos, entry)
	}
	if opts.GetAudio() != "" {
		path, err := clean("audio", opts.GetAudio())
		if err != nil {
			return refs, err
		}
		refs.audios = append(refs.audios, path)
	}
	for i, v := range opts.GetRefAudios() {
		path, err := clean(fmt.Sprintf("ref_audios[%d]", i), v)
		if err != nil {
			return refs, err
		}
		refs.audios = append(refs.audios, path)
	}
	return refs, nil
}

// encodeVideoReferences flattens the references for the C++ side: paths are
// newline-separated and each video is "frames_dir\x1ffps\x1faudio".
func encodeVideoReferences(refs videoReferences) (images, videos, audios string) {
	vids := make([]string, 0, len(refs.videos))
	for _, v := range refs.videos {
		vids = append(vids, fmt.Sprintf("%s\x1f%d\x1f%s", v.GetFramesDir(), v.GetFps(), v.GetAudio()))
	}
	return strings.Join(refs.images, "\n"), strings.Join(vids, "\n"), strings.Join(refs.audios, "\n")
}

// checkPartitionConditioning refuses conditioning the loaded MiniMax-H3 DiT
// cannot serve. A reference input on the FL2VA checkpoint does not fail in
// stable-diffusion.cpp; it renders a wrong video, so fail before generating.
func checkPartitionConditioning(partition string, opts *pb.GenerateVideoRequest, refs videoReferences) error {
	hasKeyframe := opts.GetStartImage() != "" || opts.GetEndImage() != ""
	hasReference := refs.any()

	if hasKeyframe && hasReference {
		return fmt.Errorf("stablediffusion-ggml: keyframes (start_image/end_image) and reference " +
			"conditioning (ref_images/ref_videos/ref_audios/audio) cannot be used together")
	}
	if partition == partitionFL2VA && hasReference {
		return fmt.Errorf("stablediffusion-ggml: the FL2VA checkpoint serves t2va and keyframes only; " +
			"reference conditioning (ref_images/ref_videos/ref_audios/audio) needs the REF2VA checkpoint. " +
			"Use start_image for first-frame conditioning instead")
	}
	return nil
}

// Copied from Purego internal/strings
// TODO: We should upstream sending []string
func hasSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}

func CString(name string) *byte {
	if hasSuffix(name, "\x00") {
		return &(*(*[]byte)(unsafe.Pointer(&name)))[0]
	}
	b := make([]byte, len(name)+1)
	copy(b, name)
	return &b[0]
}

// resolveOptionPath resolves a relative or absolute auxiliary model path option
// against modelPath, keeping the result confined within modelPath.
func resolveOptionPath(val, modelPath string) (string, bool) {
	if val == "" {
		return "", false
	}
	if filepath.IsAbs(val) {
		if modelPath == "" {
			return "", false
		}
		cleaned := filepath.Clean(val)
		if err := utils.VerifyResolvedPath(cleaned, modelPath); err != nil {
			return "", false
		}
		return cleaned, true
	}
	if err := utils.VerifyPath(val, modelPath); err != nil {
		return "", false
	}
	return filepath.Join(modelPath, val), true
}

func (sd *SDGGML) Load(opts *pb.ModelOptions) error {
	sd.upscaleMu.Lock()
	defer sd.upscaleMu.Unlock()
	if opts == nil {
		return fmt.Errorf("missing model options")
	}
	settings, err := parseUpscaleSettings(opts)
	if err != nil {
		return err
	}
	if sd.upscaler != 0 {
		return fmt.Errorf("free the existing upscaler before loading another model")
	}
	sd.upscale = settings
	if settings.enabled {
		return nil
	}

	sd.threads = int(opts.Threads)

	modelPath := opts.ModelPath
	sd.loraRules = loraRulesFor(modelPath, opts.Options)

	modelFile := opts.ModelFile
	modelPathC := modelPath

	var diffusionModel int

	var oo []string
	for _, op := range opts.Options {
		if op == "diffusion_model" {
			diffusionModel = 1
			continue
		}

		// If it's an option path, resolve it against the model path while
		// preserving absolute paths already inside opts.ModelPath.
		if key, val, ok := strings.Cut(op, ":"); ok && (strings.Contains(key, "path") || strings.Contains(key, "tokenizer")) {
			if resolved, ok := resolveOptionPath(val, opts.ModelPath); ok {
				oo = append(oo, key+":"+resolved)
			}
		} else {
			oo = append(oo, op)
		}
	}

	fmt.Fprintf(os.Stderr, "Options: %+v\n", oo)

	// At the time of writing Purego doesn't recurse into slices and convert Go strings to pointers so we need to do that
	var keepAlive []any
	options := make([]uintptr, len(oo), len(oo)+1)
	for i, op := range oo {
		bytep := CString(op)
		options[i] = uintptr(unsafe.Pointer(bytep))
		keepAlive = append(keepAlive, bytep)
	}

	sd.cfgScale = opts.CFGScale
	sigmas, err := parseCustomSigmas(opts.Options)
	if err != nil {
		return fmt.Errorf("invalid model option: %w", err)
	}
	sd.customSigmas = sigmas
	// Read from the unfiltered list: none of the tiling options name a path, so
	// the resolution pass above neither rewrites nor drops them.
	sd.vaeTiling = parseVAETiling(opts.Options)
	sd.videoPartition = detectVideoPartition(modelFile, opts.Options)

	ret := LoadModel(modelFile, modelPathC, options, opts.Threads, diffusionModel)
	runtime.KeepAlive(keepAlive)
	fmt.Fprintf(os.Stderr, "LoadModel: %d\n", ret)
	if ret != 0 {
		return fmt.Errorf("could not load model")
	}

	return nil
}

// watchCancel asks upstream to stop the running generation once ctx is done.
// The returned function ends the watch and waits for it, so no request to stop
// can reach a later generation.
func watchCancel(ctx context.Context) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
		case <-stop:
			return
		}
		fmt.Fprintln(os.Stderr, "GenerateImage: caller gone, cancelling generation")
		// Upstream drops a request that arrives before the generation has
		// started, so repeat it until the native call returns.
		retry := time.NewTicker(cancelRetryInterval)
		defer retry.Stop()
		for {
			CancelGen()
			select {
			case <-stop:
				return
			case <-retry.C:
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

// GenerateImage renders an image into opts.Dst.
//
// Sampling is one long blocking native call, so the call context is watched on
// a goroutine that asks upstream to stop when the caller disconnects. Without
// that, core releases the staged input files as soon as the gRPC call is
// cancelled and the render keeps going while reading paths that no longer
// exist, which surfaces as "Failed to load image" on references that were
// present at request time.
func (sd *SDGGML) GenerateImage(ctx context.Context, opts *pb.GenerateImageRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if err := sd.checkPrompts(opts.PositivePrompt, opts.NegativePrompt); err != nil {
		return err
	}

	t := opts.PositivePrompt
	dst := opts.Dst
	negative := opts.NegativePrompt
	srcImage := opts.Src

	var maskImage string
	if opts.EnableParameters != "" {
		if strings.Contains(opts.EnableParameters, "mask:") {
			parts := strings.Split(opts.EnableParameters, "mask:")
			if len(parts) > 1 {
				maskPath := strings.TrimSpace(parts[1])
				if maskPath != "" {
					maskImage = maskPath
				}
			}
		}
	}

	// At the time of writing Purego doesn't recurse into slices and convert Go strings to pointers so we need to do that
	var keepAlive []any
	refImagesCount := len(opts.RefImages)
	refImages := make([]uintptr, refImagesCount, refImagesCount+1)
	for i, ri := range opts.RefImages {
		bytep := CString(ri)
		refImages[i] = uintptr(unsafe.Pointer(bytep))
		keepAlive = append(keepAlive, bytep)
	}

	// Default strength for img2img (0.75 is a good default)
	strength := float32(0.75)

	stopWatch := watchCancel(ctx)
	defer stopWatch()

	// free'd by GenImage
	p := ImgGenParamsNew()
	ImgGenParamsSetPrompts(p, t, negative)
	ImgGenParamsSetDimensions(p, int(opts.Width), int(opts.Height))
	ImgGenParamsSetSeed(p, int64(opts.Seed))
	if len(sd.customSigmas) > 0 {
		ImgGenParamsSetCustomSigmas(p, uintptr(unsafe.Pointer(&sd.customSigmas[0])), len(sd.customSigmas))
	}
	// Tiling decodes the latent in overlapping tiles, so the VAE compute buffer
	// scales with the tile rather than with the image. That is the difference
	// between working and failing on any device that caps a single allocation
	// (RADV reports a 4GiB maxMemoryAllocationSize, for one) or that simply
	// does not have the VRAM for a full-frame decode at high resolution.
	//
	// Only the setters the operator configured are called, so an unset tile
	// size or overlap keeps the library's own default.
	vaep := ImgGenParamsGetVaeTilingParams(p)
	TilingParamsSetEnabled(vaep, sd.vaeTiling.enabled)
	if sd.vaeTiling.hasTileSize {
		TilingParamsSetTileSizes(vaep, sd.vaeTiling.tileSizeX, sd.vaeTiling.tileSizeY)
	}
	if sd.vaeTiling.hasOverlap {
		TilingParamsSetTargetOverlap(vaep, sd.vaeTiling.targetOverlap)
	}

	ret := GenImage(p, int(opts.Step), dst, sd.cfgScale, srcImage, strength, maskImage, refImages, refImagesCount)
	runtime.KeepAlive(sd.customSigmas)
	runtime.KeepAlive(keepAlive)
	fmt.Fprintf(os.Stderr, "GenImage: %d\n", ret)
	if ret == genImageCancelled {
		return status.Error(codes.Canceled, "image generation cancelled")
	}
	if ret != 0 {
		return fmt.Errorf("inference failed")
	}

	return nil
}

func (sd *SDGGML) GenerateVideo(opts *pb.GenerateVideoRequest) error {
	dst := opts.Dst
	if dst == "" {
		return fmt.Errorf("dst is empty")
	}

	width := int(opts.Width)
	height := int(opts.Height)
	if width == 0 {
		width = 512
	}
	if height == 0 {
		height = 512
	}

	numFrames := int(opts.NumFrames)
	if numFrames <= 0 {
		numFrames = 16
	}

	// MiniMax-H3 runs at 24 fps with guidance 1 (the engine overrides the fps);
	// the partition is only known for H3 files, so other models keep 16 and 5.
	isH3 := sd.videoPartition != ""
	fps := int(opts.Fps)
	if fps <= 0 {
		fps = 16
		if isH3 {
			fps = 24
		}
	}

	steps := int(opts.Step)
	if steps <= 0 {
		steps = 20
	}

	cfg := opts.CfgScale
	if cfg == 0 {
		cfg = sd.cfgScale
	}
	if cfg == 0 {
		cfg = 5.0
		if isH3 {
			cfg = 1.0
		}
	}

	if err := sd.checkPrompts(opts.Prompt, opts.NegativePrompt); err != nil {
		return err
	}
	if err := checkVideoRequestParams(opts.Params); err != nil {
		return err
	}
	refs, err := gatherVideoReferences(opts)
	if err != nil {
		return err
	}
	if err := checkPartitionConditioning(sd.videoPartition, opts, refs); err != nil {
		return err
	}
	refImages, refVideos, refAudios := encodeVideoReferences(refs)

	// sd_vid_gen_params_new allocates; gen_video frees it after the generation call.
	p := VidGenParamsNew()
	VidGenParamsSetPrompts(p, opts.Prompt, opts.NegativePrompt)
	VidGenParamsSetDimensions(p, width, height)
	VidGenParamsSetSeed(p, int64(opts.Seed))
	VidGenParamsSetVideoFrames(p, numFrames)

	fmt.Fprintf(os.Stderr, "GenerateVideo: dst=%s size=%dx%d frames=%d fps=%d steps=%d cfg=%.2f\n",
		dst, width, height, numFrames, fps, steps, cfg)

	ret := GenVideo(p, steps, dst, cfg, fps, opts.StartImage, opts.EndImage, refImages, refVideos, refAudios)
	if ret != 0 {
		return fmt.Errorf("video inference failed (code %d)", ret)
	}
	return nil
}

// Presence of the backend option upscale_scale selects upscale mode.
type upscaleSettings struct {
	enabled                bool
	path                   string
	scale, tile, threads   int32
	direct                 bool
	backend, paramsBackend string
}

func parseUpscaleSettings(opts *pb.ModelOptions) (upscaleSettings, error) {
	s := upscaleSettings{threads: opts.Threads}
	image := false
	for _, op := range opts.Options {
		k, _, _ := strings.Cut(op, ":")
		if k == "upscale_scale" {
			s.enabled = true
		}
		if k == "diffusion_model" {
			image = true
		}
	}
	if !s.enabled {
		return s, nil
	}
	if image {
		return s, fmt.Errorf("upscale_scale cannot be combined with diffusion_model")
	}
	seen := make(map[string]bool)
	for _, op := range opts.Options {
		k, v, _ := strings.Cut(op, ":")
		switch k {
		case "upscale_scale", "upscale_tile_size", "upscale_direct", "backend", "params_backend":
			if seen[k] {
				return s, fmt.Errorf("duplicate upscale setting %q", k)
			}
			seen[k] = true
		}
		switch k {
		case "upscale_scale", "upscale_tile_size":
			n, err := strconv.ParseInt(v, 10, 32)
			if err != nil || (k == "upscale_scale" && n <= 0) || (k == "upscale_tile_size" && n < 0) {
				if k == "upscale_tile_size" {
					return s, fmt.Errorf("%s must be a non-negative integer", k)
				}
				return s, fmt.Errorf("%s must be a positive integer", k)
			}
			if k == "upscale_scale" {
				s.scale = int32(n)
			} else {
				s.tile = int32(n)
			}
		case "upscale_direct":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return s, fmt.Errorf("invalid upscale_direct: %w", err)
			}
			s.direct = b
		case "backend":
			s.backend = v
		case "params_backend":
			s.paramsBackend = v
		}
	}
	if s.scale <= 0 {
		return s, fmt.Errorf("upscale_scale must be configured and positive")
	}
	modelFile := opts.ModelFile
	if modelFile == "" {
		return s, fmt.Errorf("upscale model path is empty")
	}
	if filepath.IsAbs(modelFile) {
		s.path = filepath.Clean(modelFile)
	} else {
		// Verify the untrusted relative name before joining, then verify the
		// resolved result as well. VerifyPath intentionally treats absolute
		// inputs as relative, so absolute model files use VerifyResolvedPath.
		if err := utils.VerifyPath(modelFile, opts.ModelPath); err != nil {
			return s, fmt.Errorf("upscale model path is outside model path: %w", err)
		}
		s.path = filepath.Join(opts.ModelPath, modelFile)
	}
	if err := utils.VerifyResolvedPath(s.path, opts.ModelPath); err != nil {
		return s, fmt.Errorf("upscale model path is outside model path: %w", err)
	}
	// Lexical containment alone does not prevent a model symlink (or a
	// symlinked parent directory) from escaping the trusted root. Resolve
	// both, requiring an existing target, and cache only the real model path.
	realRoot, err := filepath.EvalSymlinks(opts.ModelPath)
	if err != nil {
		return s, fmt.Errorf("resolve upscale model root: %w", err)
	}
	realPath, err := filepath.EvalSymlinks(s.path)
	if err != nil {
		return s, fmt.Errorf("resolve upscale model file: %w", err)
	}
	if err := utils.VerifyResolvedPath(realPath, realRoot); err != nil {
		return s, fmt.Errorf("upscale model path is outside real model path: %w", err)
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return s, fmt.Errorf("stat upscale model file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return s, fmt.Errorf("upscale model path must be a regular file")
	}
	s.path = realPath
	for _, v := range []string{s.path, s.backend, s.paramsBackend} {
		if strings.ContainsRune(v, 0) {
			return s, fmt.Errorf("upscale settings contain NUL")
		}
	}
	return s, nil
}

func (sd *SDGGML) UpscaleImage(opts *pb.UpscaleImageRequest) error {
	sd.upscaleMu.Lock()
	defer sd.upscaleMu.Unlock()
	s := sd.upscale
	if !s.enabled {
		return fmt.Errorf("no upscale-only model loaded (configure upscale_scale)")
	}
	if opts == nil || opts.Scale <= 0 || opts.Src == "" || opts.Dst == "" || strings.ContainsRune(opts.Src, 0) || strings.ContainsRune(opts.Dst, 0) {
		return fmt.Errorf("upscale requires source, destination and positive requested scale")
	}
	if sd.upscaler == 0 {
		h := UpscalerCreate(s.path, s.direct, s.threads, s.tile, s.backend, s.paramsBackend)
		runtime.KeepAlive(s)
		if h == 0 {
			return fmt.Errorf("could not initialize ESRGAN upscaler")
		}
		detected := UpscalerScale(h)
		if detected <= 0 || detected != s.scale {
			UpscalerDestroy(h)
			return fmt.Errorf("configured upscale scale %d differs from detected native scale %d", s.scale, detected)
		}
		sd.upscaler = h
	}
	if opts.Scale != s.scale {
		return fmt.Errorf("requested upscale scale %d differs from native scale %d", opts.Scale, s.scale)
	}
	code := UpscalerRun(sd.upscaler, opts.Src, opts.Dst, opts.Scale)
	runtime.KeepAlive(opts)
	switch code {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("invalid native upscale arguments")
	case 2:
		return fmt.Errorf("upscale source decode failed")
	case 3:
		return fmt.Errorf("upscale inference failed")
	case 4:
		return fmt.Errorf("upscale output validation failed")
	case 5:
		return fmt.Errorf("upscale PNG write failed")
	default:
		return fmt.Errorf("upscale failed (native code %d)", code)
	}
}

func (sd *SDGGML) Free() error {
	sd.upscaleMu.Lock()
	defer sd.upscaleMu.Unlock()
	if sd.upscaler != 0 {
		UpscalerDestroy(sd.upscaler)
		sd.upscaler = 0
	}
	sd.upscale = upscaleSettings{}
	// Deliberately leave the existing diffusion sd_c lifecycle unchanged.
	return nil
}
