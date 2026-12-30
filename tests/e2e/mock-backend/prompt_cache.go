package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/promptcache"
	"github.com/mudler/xlog"
)

// The mock keeps a disk prompt cache under the backend contract
// (.agents/prompt-cache-backends.md), so the specs of the cluster copy run
// without an engine. A word is a token and the state is filler: the mock
// restores nothing, it reports the tokens a real backend would not compute
// again. Only prompts of at least LOCALAI_PROMPT_CACHE_MIN_TOKENS words are
// kept, which no other spec sends.

const (
	mockCacheBackend = "llama-cpp"
	mockCachePin     = "6d6f636b00000001"
	// mockCacheTPS is the prompt speed the mock claims to have measured. It is
	// slow, so a request has a reason to wait for a pull.
	mockCacheTPS = 200
	// mockCacheSaveDelay is how long after the answer the mock keeps a prompt,
	// as an engine that writes in the background. Free saves it at once, and a
	// process that is only signalled loses it.
	mockCacheSaveDelay = time.Second
)

type mockPromptCache struct {
	store  *promptcache.DiskStore
	dir    string // the model directory, <pin16>-<model16>
	compat string
	min    int
	state  int

	mu      sync.Mutex
	pending func()
}

// loadedPromptCache is the cache of the model this process serves, if any.
var loadedPromptCache atomic.Pointer[mockPromptCache]

// openPromptCache returns the cache of the loaded model, or nil when the node
// gave no root for one.
func openPromptCache(opts *pb.ModelOptions) *mockPromptCache {
	root := os.Getenv("LOCALAI_PROMPT_CACHE_ROOT") //nolint:forbidigo // a separate process, which gets its settings from the environment
	if root == "" || opts == nil {
		return nil
	}
	number := func(name string, def int) int {
		if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 { //nolint:forbidigo // see above
			return v
		}
		return def
	}
	model := sha256.Sum256([]byte(opts.Model))
	return &mockPromptCache{
		store:  promptcache.NewDiskStore(root),
		dir:    mockCachePin + "-" + hex.EncodeToString(model[:8]),
		compat: weightsID(opts.ModelFile),
		min:    number("LOCALAI_PROMPT_CACHE_MIN_TOKENS", 1024),
		state:  number("MOCK_PROMPT_CACHE_STATE_BYTES", 64<<10),
	}
}

// weightsID identifies the weights by content, so two nodes that hold the same
// file at different paths agree.
func weightsID(path string) string {
	sum := sha256.New()
	if f, err := os.Open(path); err == nil { // #nosec G304 -- a test double, LocalAI names the model file
		_, _ = io.Copy(sum, f)
		_ = f.Close()
	}
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

func (c *mockPromptCache) key(name string) promptcache.Key {
	return promptcache.Key{Backend: mockCacheBackend, ModelDir: c.dir, Name: name}
}

func (c *mockPromptCache) path(name string) string {
	return filepath.Join(c.store.Root, mockCacheBackend, c.dir, name)
}

// writeManifest says which entries this process can read. A worker pulls only
// those.
func (c *mockPromptCache) writeManifest() error {
	dir := c.path("")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(c.path(promptcache.ManifestName), fmt.Appendf(nil, `{"format":2,"compat":%q}`, c.compat), 0o600)
}

// flush saves the prompt that waits for its background write.
func (c *mockPromptCache) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending != nil {
		c.pending()
		c.pending = nil
	}
}

// use returns how many tokens of the prompt an entry of its namespace covers,
// and later keeps the prompt as an entry of its own.
func (c *mockPromptCache) use(in *pb.PredictOptions) (total, cached int) {
	var tokens []int32
	for _, w := range strings.Fields(in.Prompt) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(w))
		tokens = append(tokens, int32(h.Sum32()&0x7fffffff)) // #nosec G115 -- masked to 31 bits
	}
	if len(tokens) < c.min || in.NoPromptCache {
		return len(tokens), 0
	}
	c.flush()
	ns := "0000000000000000"
	if len(in.PromptCacheSalt) >= 16 {
		ns = in.PromptCacheSalt[:16]
	}
	name := func(n int) string {
		return c.compat + "-" + ns + "-" + promptcache.PrefixHash32(tokens[:n]) + ".cache"
	}
	for n := len(tokens); n >= c.min; n-- {
		if _, err := os.Stat(c.path(name(n))); err == nil {
			cached = n
			break
		}
	}
	now := time.Now()
	if cached == len(tokens) {
		_ = os.Chtimes(c.path(name(cached)), now, now)
		return len(tokens), cached
	}
	c.mu.Lock()
	c.pending = func() {
		// The speed is known from the first prompt on, not from the load.
		err := os.WriteFile(c.path(promptcache.SpeedName), fmt.Appendf(nil, "prefill_tps %d\n", mockCacheTPS), 0o600)
		if err == nil {
			err = c.store.Put(context.Background(), c.key(name(len(tokens))), bytes.NewReader(entryBytes(tokens, c.state)))
		}
		if err != nil {
			xlog.Warn("mock prompt cache: cannot write an entry", "error", err)
			return
		}
		if cached > 0 { // the longer entry replaces the one it extends
			_ = os.Remove(c.path(name(cached)))
		}
	}
	c.mu.Unlock()
	time.AfterFunc(mockCacheSaveDelay, c.flush)
	return len(tokens), cached
}

// entryBytes is a cache file of format version 2 (pkg/promptcache/header.go).
func entryBytes(tokens []int32, state int) []byte {
	var list, out bytes.Buffer
	n := uint64(len(tokens))
	for _, v := range []any{int32(-1), uint32(1), uint32(n), tokens, uint32(0)} { // #nosec G115 -- a prompt of a test
		_ = binary.Write(&list, binary.LittleEndian, v)
	}
	for _, v := range []any{
		uint32(0x48434143), uint32(2),
		n, uint64(0), uint64(list.Len()), uint64(state), uint64(0), uint64(0), // #nosec G115 -- small positive sizes
	} {
		_ = binary.Write(&out, binary.LittleEndian, v)
	}
	_, _ = list.WriteTo(&out)
	out.Write(make([]byte, state))
	return out.Bytes()
}
