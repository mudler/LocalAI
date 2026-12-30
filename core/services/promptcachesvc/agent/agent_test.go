package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

func TestAgent(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Prompt cache cluster agent")
}

const (
	backend  = "llama-cpp"
	modelDir = "00000000000000aa-00000000000000bb"
	model16  = "00000000000000bb"
	compat   = "00000000000000cc"
	nsA      = "00000000000000d1"
	nsB      = "00000000000000d2"
)

// fakeRemote is a store in memory.
type fakeRemote struct {
	mu      sync.Mutex
	objects map[string][]byte // by entry name
	tickets []workerctl.PromptCacheTicketRequest
	// questions are the requests without a hash that were not refused.
	questions int
	uses      [][]workerctl.PromptCacheEntryRef
	usesErr   error
	pending   []string
	commits   map[string][]string // name to supersedes
	gets      int

	reply     workerctl.PromptCacheTicketReply // Have and Older of every ticket
	ticketErr error
	refuse    map[string]error // of the ticket, by entry name
	uploadErr error
	onUpload  func(ctx context.Context)
	onGet     func(ctx context.Context, name string) (io.ReadCloser, error)
}

func (f *fakeRemote) PromptCacheTicket(_ context.Context, _ string, r workerctl.PromptCacheTicketRequest) (workerctl.PromptCacheTicketReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	err := f.ticketErr
	if err == nil {
		err = f.refuse[r.Entry.Name]
	}
	if err == nil && r.Entry.SHA256 == "" {
		f.questions++
		return workerctl.PromptCacheTicketReply{Have: f.reply.Have}, nil
	}
	f.tickets = append(f.tickets, r)
	if err != nil {
		return workerctl.PromptCacheTicketReply{}, err
	}
	f.pending = append(f.pending, r.Entry.Name)
	out := f.reply
	out.ID = int64(len(f.pending))
	return out, nil
}

func (f *fakeRemote) PromptCacheUpload(ctx context.Context, _ string, t workerctl.PromptCacheTicketReply, body io.Reader, size int64) error {
	f.mu.Lock()
	hook, fail := f.onUpload, f.uploadErr
	f.mu.Unlock()
	if hook != nil {
		hook(ctx)
	}
	if fail != nil {
		return fail
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if int64(len(b)) != size {
		return errors.New("wrong size")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[f.pending[t.ID-1]] = b
	return nil
}

func (f *fakeRemote) PromptCacheCommit(_ context.Context, _ string, id int64, supersedes []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commits[f.pending[id-1]] = supersedes
	return nil
}

func (f *fakeRemote) PromptCacheUses(_ context.Context, _ string, refs []workerctl.PromptCacheEntryRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uses = append(f.uses, refs)
	return f.usesErr
}

func (f *fakeRemote) PromptCacheDownload(ctx context.Context, name string) (io.ReadCloser, error) {
	f.mu.Lock()
	f.gets++
	b, ok := f.objects[name]
	hook := f.onGet
	f.mu.Unlock()
	if hook != nil {
		return hook(ctx, name)
	}
	if !ok {
		return nil, errors.New("status 404")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (f *fakeRemote) committed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for n := range f.commits {
		out = append(out, n)
	}
	return out
}

// fakeClock moves only when somebody sleeps or a test moves it.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	c.Add(max(d, 0))
	return ctx.Err()
}

func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// rig is an agent on a temporary root with everything around it fake.
type rig struct {
	*Agent
	root             string
	remote           *fakeRemote
	clk              *fakeClock
	mu               sync.Mutex
	set              workerctl.PromptCacheSettings
	through          int64
	synced           bool
	relayed, metered bool
	st               pc.State
}

func newRig(opts ...Option) *rig {
	r := &rig{
		root:   GinkgoT().TempDir(),
		remote: &fakeRemote{objects: map[string][]byte{}, commits: map[string][]string{}},
		clk:    &fakeClock{now: time.Now()},
		set:    workerctl.PromptCacheSettings{Cluster: &workerctl.PromptCacheCluster{}},
		synced: true, st: pc.StateOn,
	}
	locked := func(fn func()) { r.mu.Lock(); defer r.mu.Unlock(); fn() }
	r.Agent = New(r.root, r.remote,
		func() (s workerctl.PromptCacheSettings) { locked(func() { s = r.set }); return },
		func() (t int64, ok bool) { locked(func() { t, ok = r.through, r.synced }); return },
		func() (a, b bool) { locked(func() { a, b = r.relayed, r.metered }); return },
		append([]Option{
			WithClock(r.clk.Now, r.clk.Sleep),
			WithNode(func() (string, string) { return "n1", "i1" }),
			WithState(func() (s pc.State) { locked(func() { s = r.st }); return }),
		}, opts...)...)
	DeferCleanup(r.endBase)
	return r
}

func (r *rig) change(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn()
}

// drain scans and uploads until nothing can go on.
func (r *rig) drain() {
	GinkgoHelper()
	Expect(r.scan(context.Background())).To(Succeed())
	for range 300 {
		if r.stepUpload(context.Background()) > 0 {
			return
		}
	}
	Fail("the uploads never settle")
}

func (r *rig) file(name string) string { return filepath.Join(r.root, backend, modelDir, name) }

func seq(from, n int32) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = from + int32(i)
	}
	return out
}

// content is a version 2 cache file.
func content(tokens []int32, media uint32, state int) []byte {
	var list, out bytes.Buffer
	for _, v := range []any{int32(-1), uint32(1), uint32(len(tokens)), tokens, media} {
		_ = binary.Write(&list, binary.LittleEndian, v)
	}
	for _, v := range []any{uint32(0x48434143), uint32(2), uint64(len(tokens)), uint64(0), uint64(list.Len()), uint64(state), uint64(0), uint64(0)} {
		_ = binary.Write(&out, binary.LittleEndian, v)
	}
	out.Write(list.Bytes())
	out.Write(bytes.Repeat([]byte{7}, state))
	return out.Bytes()
}

func nameOf(ns string, tokens []int32) string {
	return compat + "-" + ns + "-" + pc.PrefixHash32(tokens) + ".cache"
}

// put writes a file as the backend does, last used age ago.
func (r *rig) put(name string, b []byte, age time.Duration) {
	GinkgoHelper()
	p := r.file(name)
	Expect(os.MkdirAll(filepath.Dir(p), 0o700)).To(Succeed())
	Expect(os.WriteFile(p+".tmp", b, 0o600)).To(Succeed())
	at := r.clk.Now().Add(-age)
	Expect(os.Chtimes(p+".tmp", at, at)).To(Succeed())
	Expect(os.Rename(p+".tmp", p)).To(Succeed())
}

func (r *rig) entry(ns string, tokens []int32, age time.Duration) string {
	GinkgoHelper()
	n := nameOf(ns, tokens)
	r.put(n, content(tokens, 0, 100), age)
	return n
}

func (r *rig) manifest(dir, compat string) {
	GinkgoHelper()
	p := filepath.Join(r.root, backend, dir)
	Expect(os.MkdirAll(p, 0o700)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(p, pc.ManifestName), []byte(`{"format":1,"compat":"`+compat+`"}`), 0o600)).To(Succeed())
}

// central puts an entry in the store and gives its reference.
func (r *rig) central(ns string, tokens []int32, age time.Duration) workerctl.PromptCacheEntryRef {
	b := content(tokens, 0, 100)
	n := nameOf(ns, tokens)
	sum := sha256.Sum256(b)
	r.remote.mu.Lock()
	defer r.remote.mu.Unlock()
	r.remote.objects[n] = b
	return workerctl.PromptCacheEntryRef{
		Backend: backend, ModelDir: modelDir, Name: n, URL: n, Size: int64(len(b)),
		NTokens: int64(len(tokens)), AgeMs: age.Milliseconds(), SHA256: hex.EncodeToString(sum[:]), PrefillTPS: 1000,
	}
}

// files lists the model directory, without the manifest.
func (r *rig) files() []string {
	l, _ := os.ReadDir(filepath.Join(r.root, backend, modelDir))
	out := []string{}
	for _, e := range l {
		if e.Name() != pc.ManifestName {
			out = append(out, e.Name())
		}
	}
	return out
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
