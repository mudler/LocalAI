package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	sidecarpkg "github.com/mudler/LocalAI/pkg/sidecar"
)

// sidecar is one running `coli serve` on a loopback port, with the API key
// that every request to it carries.
type sidecar struct {
	*sidecarpkg.Process

	baseURL string
	apiKey  string
	client  *http.Client
	pid     int
}

func randomKey() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// baseEnv is this process's environment without the backend's own
// COLIBRI_* settings and without the cap channels: coli checks every variable
// that starts with COLI and warns about the ones it does not know, and it
// removes COLI_PROFILE_CAP and COLI_PLAN_CAP itself before the gateway, so
// passing them on only hides that they cannot work as environment variables
// (parseLoad turns them into --cap).
func baseEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "COLIBRI_") {
			continue
		}
		if k, _, ok := strings.Cut(kv, "="); ok && isPlanCapEnv(k) {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// childEnv is the environment of coli. The API key keeps other local users
// off the loopback port. TMPDIR is where coli keeps its pid and stop files.
// The model's env is appended last: os/exec keeps the last value of a
// duplicate variable, so it wins over the host's and over the defaults run.sh
// exports.
func childEnv(c loadConfig, key, stateDir string) []string {
	env := append(baseEnv(),
		"COLI_API_KEY="+key,
		"PYTHONUNBUFFERED=1",
		"PYTHONDONTWRITEBYTECODE=1",
	)
	if stateDir != "" {
		env = append(env, "TMPDIR="+stateDir)
	}
	return append(env, c.env...)
}

// engineEnvKnobs are the colibri variables that size or place the engine. They
// are logged when coli serve starts, so a setting that did not arrive is easy
// to spot; none of them is a secret.
var engineEnvKnobs = []string{
	"COLI_CUDA", "COLI_VULKAN", "COLI_GPU", "COLI_POLICY",
	"CUDA_DENSE", "CUDA_EXPERT_GB", "DSV4_CUDA",
	"RAM_GB", "KV8", "KV16", "KV_TQ",
}

// engineEnvSummary lists the engine knobs that are set in env, for the log
// line of a start. A value that a later entry overrides is the one reported.
func engineEnvSummary(env []string) string {
	values := make(map[string]string, len(engineEnvKnobs))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			values[k] = v
		}
	}
	parts := make([]string, 0, len(engineEnvKnobs))
	for _, k := range engineEnvKnobs {
		if v, set := values[k]; set {
			parts = append(parts, k+"="+v)
		}
	}
	return strings.Join(parts, " ")
}

// startColiServe starts coli serve and waits until its /health answers ok.
func startColiServe(ctx context.Context, c loadConfig, stateDir string) (*sidecar, error) {
	key, err := randomKey()
	if err != nil {
		return nil, err
	}
	s := &sidecar{apiKey: key, client: &http.Client{}}
	env := childEnv(c, key, stateDir)
	fields := []any{"model", c.modelDir}
	if knobs := engineEnvSummary(env); knobs != "" {
		fields = append(fields, "engine_env", knobs)
	}
	p, err := sidecarpkg.Start(ctx, sidecarpkg.Config{
		Backend: backendName,
		Server:  "coli serve",
		Command: func(port int) (string, []string) {
			return c.command(append(c.serveArgs(), "--host", "127.0.0.1", "--port", strconv.Itoa(port))...)
		},
		Env: env,
		Dir: c.modelDir,
		Ready: func(ctx context.Context, baseURL string) bool {
			st, err := s.health(ctx, baseURL)
			return err == nil && st == "ok"
		},
		StartTimeout: c.startTimeout,
		StopTimeout:  c.stopTimeout,
		LogFields:    fields,
	})
	if err != nil {
		return nil, err
	}
	s.Process, s.baseURL, s.pid = p, p.BaseURL(), p.Pid()
	return s, nil
}

// health is the body of GET /health.
type health struct {
	Status string `json:"status"`
	Arch   string `json:"arch"`
}

// probe asks /health once. The status is the gateway's own word for its
// state ("ok", "restarting", ...).
func (s *sidecar) probe(ctx context.Context) (status string, err error) {
	return s.health(ctx, s.baseURL)
}

func (s *sidecar) health(ctx context.Context, baseURL string) (status string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/health", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var h health
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&h)
	if h.Status == "" {
		h.Status = strconv.Itoa(resp.StatusCode)
	}
	return h.Status, nil
}

// post sends a JSON request to the gateway.
func (s *sidecar) post(ctx context.Context, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+path, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	return s.client.Do(req)
}
