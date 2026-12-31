package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/xlog"
)

const (
	defaultStartTimeout = 2 * time.Minute
	defaultStopTimeout  = 30 * time.Second
	// The model loads on the first session, which can take minutes for a
	// large quantization on a slow disk.
	defaultWarmupTimeout = 30 * time.Minute
	// The speech energy above which a 20 ms window of input counts as voice
	// for input_audio_buffer.speech_started (RMS of 16-bit samples).
	defaultVADThreshold = 500.0
)

// loadConfig is what Load reads from the model config.
type loadConfig struct {
	model     string // the LLM GGUF; the other modules sit beside it
	ctx       int32
	gpuLayers int32
	threads   int32

	useTTS        bool // load the speech modules and allow audio output
	warmup        bool // load the model in Load, not on the first request
	startTimeout  time.Duration
	stopTimeout   time.Duration
	warmupTimeout time.Duration
	vadThreshold  float64
	// The most silent units the backend feeds the model while it waits for a
	// reply that the model has not started yet.
	maxPadUnits int
	// The most slices the vision encoder cuts an image or video frame into,
	// beside its overview; 0 leaves the choice to the server.
	maxSliceNums int
}

// modulePaths are the files the server finds beside the LLM GGUF. The
// server picks the first *.gguf of each directory (projector files apart,
// except for the TTS projector), so the check here does the same.
type modulePaths struct {
	vision, audio, tts, ttsProjector string
	token2wav                        []string
}

// token2wavFiles are the files of the token2wav-gguf directory the server
// loads by name.
var token2wavFiles = []string{"encoder.gguf", "flow_matching.gguf", "flow_extra.gguf", "causal_hift.gguf", "prompt_cache.gguf"}

func parseLoad(opts *pb.ModelOptions) (loadConfig, error) {
	c := loadConfig{
		ctx:           opts.GetContextSize(),
		gpuLayers:     opts.GetNGPULayers(),
		threads:       opts.GetThreads(),
		useTTS:        true,
		warmup:        true,
		startTimeout:  defaultStartTimeout,
		stopTimeout:   defaultStopTimeout,
		warmupTimeout: defaultWarmupTimeout,
		vadThreshold:  defaultVADThreshold,
		maxPadUnits:   20,
		// On a CUDA build on Jetson Thor, images that the server cuts into
		// slices (an overview and two or more chunks) make the next decode
		// return a run of underscores, every request after it too, and in
		// some runs crash the server; one slice gave correct answers in
		// every run. One slice costs detail on large images.
		maxSliceNums: 1,
	}
	model, err := modelPath(opts)
	if err != nil {
		return c, err
	}
	c.model = model

	kv := map[string]string{}
	for _, o := range opts.GetOptions() {
		k, v, _ := strings.Cut(o, ":")
		kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := kv[k]
		switch k {
		case "use_tts", "warmup":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return c, fmt.Errorf("%s: %s must be true or false", backendName, k)
			}
			if k == "use_tts" {
				c.useTTS = b
			} else {
				c.warmup = b
			}
		case "start_timeout", "stop_timeout", "warmup_timeout":
			d, err := parseSeconds(v)
			if err != nil {
				return c, fmt.Errorf("%s: %s: %w", backendName, k, err)
			}
			switch k {
			case "start_timeout":
				c.startTimeout = d
			case "stop_timeout":
				c.stopTimeout = d
			default:
				c.warmupTimeout = d
			}
		case "vad_threshold":
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f <= 0 {
				return c, fmt.Errorf("%s: vad_threshold must be a positive number", backendName)
			}
			c.vadThreshold = f
		case "max_pad_units":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return c, fmt.Errorf("%s: max_pad_units must be a whole number", backendName)
			}
			c.maxPadUnits = n
		case "max_slice_nums":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 9 {
				return c, fmt.Errorf("%s: max_slice_nums must be a whole number from 0 to 9", backendName)
			}
			c.maxSliceNums = n
		default:
			xlog.Warn(backendName+": ignoring unknown model option", "option", k)
		}
	}

	if _, err := findModules(c.model, c.useTTS); err != nil {
		return c, err
	}
	return c, nil
}

func parseSeconds(v string) (time.Duration, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, errors.New("must be a positive number of seconds")
	}
	return time.Duration(n) * time.Second, nil
}

func modelPath(opts *pb.ModelOptions) (string, error) {
	p := opts.GetModelFile()
	if p == "" {
		p = opts.GetModel()
		if p != "" && !filepath.IsAbs(p) && opts.GetModelPath() != "" {
			p = filepath.Join(opts.GetModelPath(), p)
		}
	}
	if p == "" {
		return "", errors.New(backendName + ": no model given")
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("%s: model %s: %w", backendName, p, err)
	}
	st, err := os.Stat(p)
	if err != nil {
		return "", fmt.Errorf("%s: model %s: %w", backendName, p, err)
	}
	if st.IsDir() {
		return "", fmt.Errorf("%s: model %s is a directory; point the model at the LLM GGUF of the MiniCPM-o layout", backendName, p)
	}
	if !strings.HasSuffix(strings.ToLower(p), ".gguf") {
		return "", fmt.Errorf("%s: model %s is not a GGUF file", backendName, p)
	}
	return p, nil
}

// findModules checks the layout of the official GGUF repository beside the
// LLM file, so a model that is not MiniCPM-o fails at Load with the name of
// the missing file rather than in the middle of the first request:
//
//	audio/*.gguf  vision/*.gguf  tts/*-tts-*.gguf  tts/*projector*.gguf
//	token2wav-gguf/{encoder,flow_matching,flow_extra,causal_hift,prompt_cache}.gguf
//
// The speech files are needed only with use_tts.
func findModules(model string, useTTS bool) (modulePaths, error) {
	root := filepath.Dir(model)
	var m modulePaths
	var err error
	if m.audio, err = firstGGUF(filepath.Join(root, "audio"), false); err != nil {
		return m, err
	}
	if m.vision, err = firstGGUF(filepath.Join(root, "vision"), false); err != nil {
		return m, err
	}
	if !useTTS {
		return m, nil
	}
	if m.tts, err = firstGGUF(filepath.Join(root, "tts"), false); err != nil {
		return m, err
	}
	if m.ttsProjector, err = firstGGUF(filepath.Join(root, "tts"), true); err != nil {
		return m, err
	}
	for _, f := range token2wavFiles {
		p := filepath.Join(root, "token2wav-gguf", f)
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			return m, fmt.Errorf("%s: missing speech decoder file %s (set use_tts:false to serve text only)", backendName, p)
		}
		m.token2wav = append(m.token2wav, p)
	}
	return m, nil
}

// firstGGUF returns the first GGUF of dir in name order, as the server picks
// it: projector files only when projector is true, others otherwise.
func firstGGUF(dir string, projector bool) (string, error) {
	kind := "model"
	if projector {
		kind = "projector"
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("%s: missing module directory %s (the MiniCPM-o layout keeps a %s GGUF there, beside the LLM)", backendName, dir, kind)
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".gguf") {
			continue
		}
		if strings.Contains(n, "projector") != projector {
			continue
		}
		names = append(names, n)
	}
	if len(names) == 0 {
		return "", fmt.Errorf("%s: missing %s GGUF in %s", backendName, kind, dir)
	}
	sort.Strings(names)
	return filepath.Join(dir, names[0]), nil
}

// argv is the command line of llama-omni-server for port. The server takes
// llama.cpp's common flags; the backend passes only what the model config
// sets. --host is always loopback: the server has no access key.
func (c loadConfig) argv(port int) []string {
	a := []string{"-m", c.model, "--host", "127.0.0.1", "--port", strconv.Itoa(port)}
	if c.ctx > 0 {
		a = append(a, "-c", strconv.Itoa(int(c.ctx)))
	}
	if c.gpuLayers > 0 {
		a = append(a, "-ngl", strconv.Itoa(int(c.gpuLayers)))
	}
	if c.threads > 0 {
		a = append(a, "-t", strconv.Itoa(int(c.threads)))
	}
	return a
}
