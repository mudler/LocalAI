package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/lineengine"
)

// maxSlots is the most batch slots Basalt v0.12 runs (--max-running 1..64).
const maxSlots = 64

// loadConfig is the parsed form of ModelOptions.
type loadConfig struct {
	enginePath   string
	basaltRoot   string
	python       string
	model        string // the .basalt model file
	ctxSize      int
	gpu          string
	kv           string
	spec         string
	drafter      string
	slots        int
	grammar      bool
	extraArgs    []string
	env          []string
	readyTimeout time.Duration
	stopTimeout  time.Duration
}

// engineArgs is the command line after --serve. The engine lets a later flag
// win, so engine_args can override what the options chose.
func (c loadConfig) engineArgs() []string {
	args := []string{"--model", c.model}
	if c.ctxSize > 0 {
		args = append(args, "--max-context", strconv.Itoa(c.ctxSize))
	}
	if c.gpu != "" {
		args = append(args, "--gpu", c.gpu)
	}
	if c.kv != "" {
		args = append(args, "--kv", c.kv)
	}
	if c.spec != "" {
		args = append(args, "--spec", c.spec)
	}
	if c.drafter != "" {
		args = append(args, "--drafter", c.drafter)
	}
	if c.slots > 1 {
		args = append(args, "--max-running", strconv.Itoa(c.slots))
	}
	if c.grammar {
		args = append(args, "--grammar", "on")
	}
	return append(args, c.extraArgs...)
}

func (c loadConfig) engineConfig() engineConfig {
	return engineConfig{Path: c.enginePath, Args: c.engineArgs(), Env: c.env,
		ReadyTimeout: c.readyTimeout, StopTimeout: c.stopTimeout, Batch: c.slots > 1}
}

// kvTypes are LocalAI's cache type names that Basalt has under another name.
var kvTypes = map[string]string{"f16": "fp16", "q8_0": "int8", "f32": "f32"}

func parseLoad(opts *pb.ModelOptions) (loadConfig, error) {
	c := loadConfig{ctxSize: int(opts.GetContextSize()), gpu: strings.TrimSpace(opts.GetMainGPU())}
	kv, many := lineengine.SplitOptions(opts.GetOptions(), "env")
	for _, v := range many["env"] {
		if !strings.Contains(v, "=") {
			return c, fmt.Errorf("basalt: env option %q must be KEY=VALUE", v)
		}
		c.env = append(c.env, v)
	}
	for k, v := range opts.GetEnvVars() {
		c.env = append(c.env, k+"="+v)
	}

	c.enginePath = firstOf(kv["engine_path"], os.Getenv("BASALT_ENGINE_PATH"))
	if c.enginePath == "" {
		return c, errors.New("basalt: no engine executable configured; set the engine_path option (or BASALT_ENGINE_PATH)")
	}
	p, err := cleanExecutable(c.enginePath)
	if err != nil {
		return c, fmt.Errorf("basalt: engine_path %q is not an absolute path to an executable file", c.enginePath)
	}
	c.enginePath = p
	c.basaltRoot = firstOf(kv["basalt_root"], os.Getenv("BASALT_ROOT"))
	if c.basaltRoot == "" {
		return c, errors.New("basalt: basalt_root option (the Basalt tree whose Python modules render prompts and read replies) is required")
	}
	c.python = kv["python"]

	if c.model, err = modelFile(opts, kv); err != nil {
		return c, err
	}

	c.kv = firstOf(kv["kv"], opts.GetCacheTypeKey())
	if t, ok := kvTypes[c.kv]; ok {
		c.kv = t
	}
	c.spec, c.drafter = kv["spec"], kv["drafter"]
	if c.spec != "" {
		if n, err := strconv.Atoi(c.spec); err != nil || n < 0 {
			return c, fmt.Errorf("basalt: spec %q must be a count of draft tokens (0 turns drafting off)", c.spec)
		}
	}
	if v := firstOf(kv["slots"], kv["max_running"], kv["parallel"]); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxSlots {
			return c, fmt.Errorf("basalt: slots %q must be between 1 and %d", v, maxSlots)
		}
		c.slots = n
	}
	switch v := kv["grammar"]; v {
	case "", "off", "false":
	case "on", "true":
		c.grammar = true
	default:
		return c, fmt.Errorf("basalt: grammar %q must be on or off", v)
	}
	if v := kv["vision"]; v != "" && v != "off" {
		return c, errors.New("basalt: the vision option is not supported yet: this backend sends text and token ids only")
	}
	c.extraArgs = lineengine.SplitArgs(kv["engine_args"])
	if c.readyTimeout, err = lineengine.PositiveDuration(kv, "ready_timeout", 30*time.Minute); err != nil {
		return c, errors.New("basalt: " + err.Error())
	}
	if c.stopTimeout, err = lineengine.PositiveDuration(kv, "stop_timeout", lineengine.DefaultStopTimeout); err != nil {
		return c, errors.New("basalt: " + err.Error())
	}
	return c, nil
}

// modelFile finds the .basalt file: the model option, else the model_file
// option, else the model name under the models directory.
func modelFile(opts *pb.ModelOptions, kv map[string]string) (string, error) {
	cands := []string{}
	if v := kv["model_file"]; v != "" {
		if filepath.IsAbs(v) {
			cands = append(cands, v)
		} else {
			cands = append(cands, filepath.Join(opts.GetModelPath(), v))
		}
	}
	if f := opts.GetModelFile(); f != "" {
		cands = append(cands, f)
	}
	if m := opts.GetModel(); m != "" {
		cands = append(cands, filepath.Join(opts.GetModelPath(), m))
	}
	for _, p := range cands {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		if !isBasaltFile(p) {
			return "", fmt.Errorf("basalt: %s is not a Basalt model file (.basalt); convert the model with Basalt's tools first", filepath.Base(p))
		}
		return p, nil
	}
	return "", errors.New("basalt: no .basalt model file found (set the model to the file's name)")
}

// basaltMagic starts every Basalt model file (tools/model_file.py).
const basaltMagic = "BASALTMF"

func isBasaltFile(p string) bool {
	f, err := os.Open(p) // #nosec G304 -- the model file the model config names
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, len(basaltMagic))
	if _, err := f.Read(b); err != nil {
		return false
	}
	return string(b) == basaltMagic
}

func firstOf(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func cleanExecutable(p string) (string, error) { return lineengine.CleanExecutable(p) }
