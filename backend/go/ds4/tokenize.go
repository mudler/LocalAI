package main

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/grpc/grpcerrors"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/sidecar"
)

// cliProgram is the ds4 command line tool packaged next to the backend;
// ds4-server has no tokenization endpoint.
var cliProgram = besideExecutable("ds4")

// tokenizeTimeout bounds one `ds4 --dump-tokens`, which reads only the
// GGUF's metadata and vocabulary. TokenizeString gets no request context.
const tokenizeTimeout = 2 * time.Minute

// tokenLine is the first line `ds4 --dump-tokens` prints: the ids, as
// [1, 2, 3], or [] for no tokens.
var tokenLine = regexp.MustCompile(`^\[(-?[0-9]+(, -?[0-9]+)*)?\]$`)

// TokenizeString runs `ds4 --dump-tokens` on the loaded model. It works
// whether or not ds4-server is running.
func (b *DS4) TokenizeString(opts *pb.PredictOptions) (pb.TokenizationResponse, error) {
	b.mu.RLock()
	cfg := b.cfg
	b.mu.RUnlock()
	if cfg.model == "" {
		return pb.TokenizationResponse{}, grpcerrors.ModelNotLoaded(backendName)
	}
	ctx, cancel := context.WithTimeout(context.Background(), tokenizeTimeout)
	defer cancel()
	ids, err := tokenize(ctx, cfg, opts.GetPrompt())
	if err != nil {
		return pb.TokenizationResponse{}, err
	}
	return pb.TokenizationResponse{Length: int32(len(ids)), Tokens: ids}, nil // #nosec G115 -- a prompt has far fewer than 2^31 tokens
}

// tokenize runs `ds4 -m MODEL --dump-tokens --raw-prompt --prompt-file
// /dev/stdin` with text on stdin. ds4 seeks in its prompt file to size it,
// so stdin is a file, not a pipe (see promptFile).
func tokenize(ctx context.Context, cfg loadConfig, text string) ([]int32, error) {
	in, err := promptFile(text)
	if err != nil {
		return nil, fmt.Errorf("ds4: tokenize: %w", err)
	}
	defer func() { _ = in.Close() }()

	prog, args := nativeCommand(cliProgram, []string{"-m", cfg.model, "--dump-tokens", "--raw-prompt", "--prompt-file", "/dev/stdin"})
	// #nosec G204 -- prog is the packaged ds4 or its loader; argv is passed without a shell
	cmd := exec.CommandContext(ctx, prog, args...)
	cmd.Stdin = in
	// ds4 opens the engine too, which would write its own, empty expert
	// profile over the one ds4-server writes (see parseLoad).
	cmd.Env = nativeEnv(cliProgram, append(childEnv(cfg), "DS4_EXPERT_PROFILE="))
	cmd.Dir = filepath.Dir(cfg.model)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ds4: tokenization with ds4 failed: %w%s", err, stderrTail(stderr.String()))
	}

	first, _, _ := strings.Cut(stdout.String(), "\n")
	m := tokenLine.FindStringSubmatch(first)
	if m == nil {
		if len(first) > 80 {
			first = first[:80] + "..."
		}
		return nil, fmt.Errorf("ds4: ds4 --dump-tokens printed %q, not a list of token ids%s", first, stderrTail(stderr.String()))
	}
	ids := []int32{}
	if m[1] != "" {
		for _, s := range strings.Split(m[1], ", ") {
			n, err := strconv.ParseInt(s, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("ds4: ds4 --dump-tokens printed the token id %q, out of range", s)
			}
			ids = append(ids, int32(n))
		}
	}
	return ids, nil
}

// stderrTail is the last lines ds4 wrote on stderr, for an error message.
// Its stdout is left out: after the ids it lists the text of each token.
func stderrTail(stderr string) string {
	out := strings.Trim(stderr, "\n")
	if out == "" {
		return ""
	}
	lines := strings.Split(out, "\n")
	if len(lines) > sidecar.TailLines {
		lines = lines[len(lines)-sidecar.TailLines:]
	}
	return "\n--- last output of ds4 ---\n" + strings.Join(lines, "\n")
}
