package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/xlog"
)

const (
	// A 50 to 160 GB model loads for minutes, and ds4-server opens its port
	// only once the model is loaded.
	defaultStartTimeout = 30 * time.Minute
	// ds4-server writes its disk KV cache when it stops.
	defaultStopTimeout = 60 * time.Second
	// How long a request of a distributed model waits for its workers.
	defaultRouteTimeout = 60 * time.Second
)

// loadConfig is everything needed to start ds4-server again after a crash.
type loadConfig struct {
	model   string // absolute path of the GGUF
	ctx     int32
	threads int32
	args    []string // the flags of the model options
	env     []string // the model's environment, KEY=VALUE

	startTimeout time.Duration
	stopTimeout  time.Duration
	routeTimeout time.Duration // 0 off distributed mode
}

// argv is the command line of ds4-server for a port. The backend alone
// decides --host and --port, and never passes --cors or --trace: the port
// has no authentication, so it stays on loopback without browser access.
func (c loadConfig) argv(port int) []string {
	a := []string{"--model", c.model}
	if c.ctx > 0 {
		a = append(a, "--ctx", strconv.Itoa(int(c.ctx)))
	}
	if c.threads > 0 {
		a = append(a, "--threads", strconv.Itoa(int(c.threads)))
	}
	// LocalAI's limit for a request without max_tokens.
	a = append(a, "--tokens", strconv.Itoa(defaultMaxTokens))
	a = append(a, "--host", "127.0.0.1", "--port", strconv.Itoa(port))
	return append(a, c.args...)
}

// defaultMaxTokens is the most a request without a positive max_tokens
// generates; ds4-server's own default is bounded only by the context.
const defaultMaxTokens = 256

// option is one model option the backend accepts: the ds4-server flag it
// becomes and the check of its value, which returns the arguments to pass.
// It returns none for a value that leaves the engine at its default, such
// as a switch that is off.
type option struct {
	key   string
	flag  string
	check func(flag, v, modelDir string) ([]string, error)
}

// options are the model options passed on to ds4-server, in the order of
// the command line. A new upstream flag is a new row.
//
// A value that means "use the engine's default" (a draft count or power of
// 0, a chunk of 0, ...) leaves the flag out, because ds4-server refuses it
// as a flag value. ds4-server's limits (the ranges of its parse_*_arg
// calls) refuse the rest.
var options = []option{
	{"mtp_path", "--mtp-model", pathValue},
	{"mtp_draft", "--mtp-draft", positiveOrDefault},
	{"mtp_margin", "--mtp-margin", mtpMargin},
	{"prefill_chunk", "--prefill-chunk", countOrDefault},
	{"power_percent", "--power", powerPercent},
	{"warm_weights", "--warm-weights", boolSwitch},
	{"quality", "--quality", boolSwitch},
	{"ssd_streaming", "--ssd-streaming", boolSwitch},
	{"ssd_streaming_cold", "--ssd-streaming-cold", boolSwitch},
	{"ssd_streaming_preload_experts", "--ssd-streaming-preload-experts", countOrDefault},
	{"ssd_streaming_cache_experts", "--ssd-streaming-cache-experts", expertsOrSize},
	{"simulate_used_memory", "--simulate-used-memory", size},
	{"directional_steering_file", "--dir-steering-file", pathValue},
	{"directional_steering_attn", "--dir-steering-attn", steeringScale},
	{"directional_steering_ffn", "--dir-steering-ffn", steeringScale},
	{"kv_cache_dir", "--kv-disk-dir", pathValue},
	{"kv_cache_space_mb", "--kv-disk-space-mb", positiveInt},
	{"kv_cache_min_tokens", "--kv-cache-min-tokens", positiveInt},
	// Layer-split distributed mode, coordinator side; workers run
	// `local-ai worker ds4-distributed`. Read only with ds4_role:coordinator.
	{"ds4_role", "--role", passValue},
	{"ds4_layers", "--layers", layers},
	{"ds4_listen", "--listen", hostPort},
}

var distributedKeys = []string{"ds4_role", "ds4_layers", "ds4_listen", "ds4_route_timeout"}

// parseLoad turns the LoadModel request into a start configuration.
func parseLoad(opts *pb.ModelOptions) (loadConfig, error) {
	c := loadConfig{
		ctx:          opts.GetContextSize(),
		threads:      opts.GetThreads(),
		startTimeout: defaultStartTimeout,
		stopTimeout:  defaultStopTimeout,
	}
	model, err := modelPath(opts)
	if err != nil {
		return c, err
	}
	c.model = model
	modelDir := filepath.Dir(model)

	kv := map[string]string{}
	for _, o := range opts.GetOptions() {
		k, v, _ := strings.Cut(o, ":")
		kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}

	known := map[string]bool{}
	for _, o := range options {
		known[o.key] = true
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	routeTimeout := defaultRouteTimeout
	profile := ""
	for _, k := range keys {
		v := kv[k]
		switch k {
		case "ds4_route_timeout":
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return c, errors.New("ds4: ds4_route_timeout must be a positive integer")
			}
			routeTimeout = time.Duration(n) * time.Second
			continue
		case "expert_profile_path":
			if v != "" && !filepath.IsAbs(v) {
				v = filepath.Join(modelDir, v)
			}
			profile = v
			continue
		case "start_timeout", "stop_timeout":
			d, err := parseSeconds(v)
			if err != nil {
				return c, fmt.Errorf("ds4: %s: %w", k, err)
			}
			if k == "start_timeout" {
				c.startTimeout = d
			} else {
				c.stopTimeout = d
			}
			continue
		}
		if !known[k] {
			xlog.Warn("ds4: ignoring unknown model option", "option", k)
		}
	}

	// Any other role runs single-node.
	distributed := kv["ds4_role"] == "coordinator"
	if !distributed {
		if role, set := kv["ds4_role"]; set {
			xlog.Warn("ds4: ignoring ds4_role, which only takes coordinator; running single-node", "ds4_role", role)
		}
		for _, k := range distributedKeys[1:] {
			if _, set := kv[k]; set {
				xlog.Warn("ds4: ignoring a distributed option without ds4_role:coordinator", "option", k)
			}
		}
	}

	for _, o := range options {
		v, set := kv[o.key]
		if !set {
			continue
		}
		if strings.HasPrefix(o.key, "ds4_") && !distributed {
			continue
		}
		args, err := o.check(o.flag, v, modelDir)
		if err != nil {
			return c, fmt.Errorf("ds4: %s %w", o.key, err)
		}
		c.args = append(c.args, args...)
	}
	// The engine steered only with a scale set; ds4-server applies an FFN
	// scale of 1 to a steering file given alone, so the 0 the engine got is
	// passed on.
	if hasFlag(c.args, "--dir-steering-file") && !hasFlag(c.args, "--dir-steering-attn") && !hasFlag(c.args, "--dir-steering-ffn") {
		c.args = append(c.args, "--dir-steering-ffn", "0")
	}
	if distributed && (kv["ds4_layers"] == "" || kv["ds4_listen"] == "") {
		return c, errors.New("ds4: ds4_role:coordinator requires ds4_layers and ds4_listen")
	}
	if distributed {
		c.routeTimeout = routeTimeout
	}

	envVars := opts.GetEnvVars()
	envKeys := make([]string, 0, len(envVars))
	for k := range envVars {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	for _, k := range envKeys {
		c.env = append(c.env, k+"="+envVars[k])
	}
	// ds4-server has no --expert-profile, but the engine reads the variable
	// when its option is unset, which ds4-server never sets. The option
	// comes last, so it wins as it did over the variable.
	if profile != "" {
		c.env = append(c.env, "DS4_EXPERT_PROFILE="+profile)
	}
	return c, nil
}

// modelPath is the absolute path of the GGUF. It must exist, so a model
// config without an explicit backend is not taken by ds4 when LocalAI
// probes the backends.
func modelPath(opts *pb.ModelOptions) (string, error) {
	p := opts.GetModelFile()
	if p == "" {
		p = opts.GetModel()
		if p != "" && !filepath.IsAbs(p) && opts.GetModelPath() != "" {
			p = filepath.Join(opts.GetModelPath(), p)
		}
	}
	if p == "" {
		return "", errors.New("ds4: no model given")
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("ds4: model %s: %w", p, err)
	}
	st, err := os.Stat(p)
	if err != nil {
		return "", fmt.Errorf("ds4: model %s: %w", p, err)
	}
	if st.IsDir() {
		return "", fmt.Errorf("ds4: model %s is a directory, not a GGUF file", p)
	}
	return p, nil
}

// childEnv is the environment of ds4-server: the host's, then the model's.
// os/exec keeps the last value of a duplicate variable, so the model's
// value wins.
func childEnv(c loadConfig) []string {
	return append(os.Environ(), c.env...)
}

func parseSeconds(v string) (time.Duration, error) {
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("want seconds (or a Go duration) above zero, got %q", v)
	}
	return time.Duration(n) * time.Second, nil
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// maxFlagInt is the largest whole number ds4-server takes for a flag.
const maxFlagInt = 1<<31 - 1

// pathValue resolves a relative path in the model's directory, where the
// gallery puts the files a model comes with. An empty path leaves the
// option unset, as the engine read it.
func pathValue(flag, v, modelDir string) ([]string, error) {
	if v == "" {
		return nil, nil
	}
	if !filepath.IsAbs(v) {
		v = filepath.Join(modelDir, v)
	}
	return []string{flag, v}, nil
}

func passValue(flag, v, _ string) ([]string, error) { return []string{flag, v}, nil }

// positiveInt is for the options that are new with ds4-server.
func positiveInt(flag, v, _ string) ([]string, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > maxFlagInt {
		return nil, fmt.Errorf("must be a whole number from 1 to %d, got %q", maxFlagInt, v)
	}
	return []string{flag, strconv.Itoa(n)}, nil
}

// positiveOrDefault takes any whole number; one below 1 meant the
// engine's default.
func positiveOrDefault(flag, v, _ string) ([]string, error) {
	n, err := strconv.Atoi(v)
	if err != nil {
		return nil, fmt.Errorf("must be a whole number, got %q", v)
	}
	if n < 1 {
		return nil, nil
	}
	if n > maxFlagInt {
		return nil, fmt.Errorf("must be at most %d, which ds4-server accepts, got %q", maxFlagInt, v)
	}
	return []string{flag, strconv.Itoa(n)}, nil
}

// countOrDefault takes a whole number from 0; 0 meant the engine's default.
func countOrDefault(flag, v, _ string) ([]string, error) {
	n, err := strconv.ParseUint(v, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("must be a whole number from 0, got %q", v)
	}
	if n == 0 {
		return nil, nil
	}
	if n > maxFlagInt {
		return nil, fmt.Errorf("must be at most %d, which ds4-server accepts, got %q", maxFlagInt, v)
	}
	return []string{flag, strconv.FormatUint(n, 10)}, nil
}

// powerPercent takes any whole number: below 1 the engine ran at 100%,
// and from 100 up it did not throttle, which is also ds4-server's default.
func powerPercent(flag, v, _ string) ([]string, error) {
	n, err := strconv.Atoi(v)
	if err != nil {
		return nil, fmt.Errorf("must be a whole number, got %q", v)
	}
	if n < 1 || n >= 100 {
		return nil, nil
	}
	return []string{flag, strconv.Itoa(n)}, nil
}

func number(v string) (float64, error) {
	f, err := strconv.ParseFloat(v, 32)
	if err != nil {
		return 0, fmt.Errorf("must be a number, got %q", v)
	}
	return f, nil
}

// mtpMargin takes any number; a negative one meant the engine's default.
func mtpMargin(flag, v, _ string) ([]string, error) {
	f, err := number(v)
	if err != nil {
		return nil, err
	}
	if f < 0 {
		return nil, nil
	}
	if f > 1000 {
		return nil, fmt.Errorf("must be at most 1000, which ds4-server accepts, got %q", v)
	}
	return []string{flag, v}, nil
}

func steeringScale(flag, v, _ string) ([]string, error) {
	f, err := number(v)
	if err != nil {
		return nil, err
	}
	if f < -100 || f > 100 {
		return nil, fmt.Errorf("must be from -100 to 100, which ds4-server accepts, got %q", v)
	}
	return []string{flag, v}, nil
}

// boolSwitch turns an option into a flag without a value. A bare option
// (`- ssd_streaming`) is on.
func boolSwitch(flag, v, _ string) ([]string, error) {
	switch strings.ToLower(v) {
	case "", "true", "1", "yes", "on":
		return []string{flag}, nil
	case "false", "0", "no", "off":
		return nil, nil
	}
	return nil, fmt.Errorf("must be true or false, got %q", v)
}

var sizeRe = regexp.MustCompile(`^([0-9]+(\.[0-9]+)?) *[A-Za-z]*$`)

// sizeAmount reads an amount of memory such as 64GB, which ds4 reads as
// GiB. ds4 checks the unit itself.
func sizeAmount(v string) (float64, bool) {
	m := sizeRe.FindStringSubmatch(v)
	if m == nil {
		return 0, false
	}
	f, err := strconv.ParseFloat(m[1], 64)
	return f, err == nil
}

// size is an amount of memory; 0 left the setting off.
func size(flag, v, _ string) ([]string, error) {
	f, ok := sizeAmount(v)
	if !ok {
		return nil, fmt.Errorf("must be an amount of memory such as 64GB, got %q", v)
	}
	if f == 0 {
		return nil, nil
	}
	return []string{flag, v}, nil
}

// expertsOrSize is a number of experts or an amount of memory such as 8GB;
// 0 leaves the engine's automatic budget.
func expertsOrSize(flag, v, _ string) ([]string, error) {
	const want = "must be a number of experts or an amount of memory such as 8GB, got %q"
	if n, err := strconv.Atoi(v); err == nil {
		switch {
		case n < 0:
			return nil, fmt.Errorf(want, v)
		case n == 0:
			return nil, nil
		}
		return []string{flag, v}, nil
	}
	f, ok := sizeAmount(v)
	if !ok {
		return nil, fmt.Errorf(want, v)
	}
	if f == 0 {
		return nil, nil
	}
	return []string{flag, v}, nil
}

var layersRe = regexp.MustCompile(`^([0-9]+):([0-9]+|output)$`)

// layers is an inclusive layer range, START:END or START:output.
func layers(flag, v, _ string) ([]string, error) {
	m := layersRe.FindStringSubmatch(v)
	if m == nil {
		return nil, fmt.Errorf("must be START:END or START:output, got %q", v)
	}
	if m[2] != "output" {
		start, err1 := strconv.Atoi(m[1])
		end, err2 := strconv.Atoi(m[2])
		if err1 != nil || err2 != nil || end < start {
			return nil, fmt.Errorf("must be START:END with END not below START, got %q", v)
		}
	}
	return []string{flag, v}, nil
}

// hostPort is HOST:PORT, which ds4-server takes as two arguments. An IPv6
// literal is not accepted.
func hostPort(flag, v, _ string) ([]string, error) {
	host, port, ok := strings.Cut(v, ":")
	n, err := strconv.Atoi(port)
	if !ok || host == "" || err != nil || n < 1 || n > 65535 {
		return nil, fmt.Errorf("must be HOST:PORT, got %q", v)
	}
	return []string{flag, host, port}, nil
}
