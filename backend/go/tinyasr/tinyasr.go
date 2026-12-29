package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/go-audio/audio"
	"github.com/go-audio/wav"
	"github.com/mudler/LocalAI/pkg/grpc/base"
	"github.com/mudler/LocalAI/pkg/grpc/grpcerrors"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/utils"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The C API of include/tinyasr.h. Returned strings are owned by the library
// object; purego copies them, so nothing is freed here.
var (
	cVersion    func() uint32
	cLoad       func(asr []byte, asrLen uintptr, vad []byte, vadLen uintptr, errBuf []byte, errLen uintptr) uintptr
	cFree       func(model uintptr)
	cSetThreads func(model uintptr, threads uint32)
	cLangCount  func(model uintptr) uint32
	cLang       func(model uintptr, i uint32) string

	cSessionNew    func(model uintptr, lang string, clock uintptr, beam uint32, lowCPU int32, errBuf []byte, errLen uintptr) uintptr
	cSessionPush   func(session uintptr, pcm []float32, n uintptr) string
	cSessionFinish func(session uintptr) string
	cSessionFree   func(session uintptr)

	cFileNew    func(model uintptr, lang string, beam uint32, errBuf []byte, errLen uintptr) uintptr
	cFilePush   func(file uintptr, pcm []float32, n uintptr)
	cFileFinish func(file uintptr)
	cFileNext   func(file uintptr) string // "" (NULL): no piece ready
	cFileLang   func(file uintptr) string
	cFileFree   func(file uintptr)
)

const (
	backendName = "tinyasr"
	sampleRate  = 16000
	// chunkSamples is how much audio one library call gets, and so how often
	// cancellation is checked and results are handed on.
	chunkSamples = sampleRate
	// maxModelBytes bounds decompression. The published packs are below 50 MB.
	maxModelBytes = 512 << 20
	errBufSize    = 1024
)

// word is one entry of the library's JSON results. Join means it is written
// without a space before it (Chinese characters, Khmer syllables).
type word struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Join  bool    `json:"join"`
}

// model is a loaded tinyasr_models. Sessions and files borrow it, so it is
// freed only once it is retired and the last of them is done.
type model struct {
	ptr       uintptr
	languages []string
	language  string // default for requests that name none
	beam      uint32 // 0: library default

	mu      sync.Mutex
	users   int
	retired bool
}

func (m *model) release() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.users--
	m.freeIfUnused()
}

func (m *model) retire() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.retired = true
	m.freeIfUnused()
}

func (m *model) freeIfUnused() {
	if m.retired && m.users == 0 && m.ptr != 0 {
		cFree(m.ptr)
		m.ptr = 0
	}
}

// TinyASR serves one TinyASR model. The library models are read-only and every
// request has its own session or file object, so requests run concurrently.
type TinyASR struct {
	base.Base

	mu    sync.Mutex
	model *model
}

func (t *TinyASR) acquire() (*model, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.model == nil {
		return nil, grpcerrors.ModelNotLoaded(backendName)
	}
	t.model.mu.Lock()
	t.model.users++
	t.model.mu.Unlock()
	return t.model, nil
}

func (t *TinyASR) swap(m *model) {
	t.mu.Lock()
	old := t.model
	t.model = m
	t.mu.Unlock()
	if old != nil {
		old.retire()
	}
}

func (t *TinyASR) Free() error {
	t.swap(nil)
	return nil
}

func option(opts *pb.ModelOptions, key string) string {
	for _, o := range opts.GetOptions() {
		k, v, ok := strings.Cut(o, ":")
		if ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isModelName(path string) bool {
	name := strings.ToLower(path)
	return strings.HasSuffix(name, ".tzf") || strings.HasSuffix(name, ".tzf.gz")
}

// readAsset reads a model file, decompressing it when its name ends in .gz:
// upstream publishes the packs gzipped and the library takes them uncompressed.
func readAsset(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var r io.Reader = f
	if strings.HasSuffix(strings.ToLower(path), ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		r = gz
	}
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(r, maxModelBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if n == 0 || n > maxModelBytes {
		return nil, fmt.Errorf("%s: empty or larger than %d bytes", filepath.Base(path), maxModelBytes)
	}
	return buf.Bytes(), nil
}

// vadPath is the vad_model: option (relative to the models directory), or else
// the Silero file next to the recognizer.
func vadPath(opts *pb.ModelOptions, modelFile string) (string, error) {
	if p := option(opts, "vad_model"); p != "" {
		if !filepath.IsAbs(p) {
			p = filepath.Join(opts.GetModelPath(), p)
		}
		return p, nil
	}
	dir := filepath.Dir(modelFile)
	for _, name := range []string{"silero_vad.onnx", "silero_vad.onnx.gz"} {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", errors.New("tinyasr: no Silero VAD model: put silero_vad.onnx(.gz) next to the model or set the vad_model: option")
}

func (t *TinyASR) Load(opts *pb.ModelOptions) error {
	modelFile := opts.GetModelFile()
	// Refuse by name first: LocalAI probes every backend with models that name
	// none, and those can be many gigabytes.
	if !isModelName(modelFile) {
		return fmt.Errorf("tinyasr: %q is not a TinyASR model (want .tzf or .tzf.gz)", filepath.Base(modelFile))
	}
	var beam uint64
	if v := option(opts, "beam_size"); v != "" {
		var err error
		if beam, err = strconv.ParseUint(v, 10, 8); err != nil || beam == 0 || beam > 32 {
			return fmt.Errorf("tinyasr: beam_size must be between 1 and 32, got %q", v)
		}
	}
	vadFile, err := vadPath(opts, modelFile)
	if err != nil {
		return err
	}
	asr, err := readAsset(modelFile)
	if err != nil {
		return fmt.Errorf("tinyasr: model: %w", err)
	}
	vad, err := readAsset(vadFile)
	if err != nil {
		return fmt.Errorf("tinyasr: VAD model: %w", err)
	}

	errBuf := make([]byte, errBufSize)
	ptr := cLoad(asr, uintptr(len(asr)), vad, uintptr(len(vad)), errBuf, uintptr(len(errBuf)))
	if ptr == 0 {
		return fmt.Errorf("tinyasr: load failed: %s", cString(errBuf))
	}
	if opts.GetThreads() > 1 {
		cSetThreads(ptr, uint32(opts.GetThreads()))
	}
	m := &model{ptr: ptr, beam: uint32(beam)}
	for i := range cLangCount(ptr) {
		m.languages = append(m.languages, cLang(ptr, i))
	}

	if lang := option(opts, "language"); lang != "" {
		// Fail at load time on a default the model cannot serve.
		f, err := m.newFile(lang)
		if err != nil {
			cFree(ptr)
			return err
		}
		cFileFree(f)
		m.language = lang
	}
	t.swap(m)
	return nil
}

func cString(b []byte) string {
	s, _, _ := bytes.Cut(b, []byte{0})
	return string(s)
}

// languageError explains a language the library refused. The library names one
// language per recognition and never detects it.
func (m *model) languageError(lang, reason string) error {
	known := strings.Join(m.languages, ", ")
	if strings.TrimSpace(lang) == "" {
		return status.Errorf(codes.InvalidArgument,
			"tinyasr: a language is required (it is not detected automatically). This model has: %s", known)
	}
	for _, l := range m.languages {
		if strings.EqualFold(l, lang) {
			return status.Errorf(codes.Internal, "tinyasr: %s", reason)
		}
	}
	return status.Errorf(codes.InvalidArgument,
		"tinyasr: unsupported language %q: give exactly one of the languages of this model: %s", lang, known)
}

func (m *model) newFile(lang string) (uintptr, error) {
	errBuf := make([]byte, errBufSize)
	f := cFileNew(m.ptr, lang, m.beam, errBuf, uintptr(len(errBuf)))
	if f == 0 {
		return 0, m.languageError(lang, cString(errBuf))
	}
	return f, nil
}

func (m *model) languageFor(requested string) string {
	if strings.TrimSpace(requested) == "" {
		return m.language
	}
	return requested
}

// appendText adds words to the text written so far, with the spacing each one
// asks for, and returns what was added.
func appendText(text *strings.Builder, words []word) string {
	start := text.Len()
	for _, w := range words {
		if !w.Join && text.Len() > 0 {
			text.WriteByte(' ')
		}
		text.WriteString(w.Text)
	}
	return text.String()[start:]
}

func nanos(seconds float64) int64 { return int64(seconds * 1e9) }

func protoWords(words []word) []*pb.TranscriptWord {
	out := make([]*pb.TranscriptWord, len(words))
	for i, w := range words {
		out[i] = &pb.TranscriptWord{Start: nanos(w.Start), End: nanos(w.End), Text: w.Text}
	}
	return out
}

// transcribe runs the full-context file pass over the audio of the request.
// onDelta, when set, gets the text of each piece as soon as it is decoded.
func (t *TinyASR) transcribe(ctx context.Context, req *pb.TranscriptRequest, onDelta func(string)) (*pb.TranscriptResult, error) {
	if req.GetDst() == "" {
		return nil, status.Error(codes.InvalidArgument, "tinyasr: no audio file in the request")
	}
	if req.GetTranslate() {
		return nil, status.Error(codes.InvalidArgument, "tinyasr: translation is not supported")
	}
	m, err := t.acquire()
	if err != nil {
		return nil, err
	}
	defer m.release()

	// Refuse a bad language before the cost of converting the audio.
	file, err := m.newFile(m.languageFor(req.GetLanguage()))
	if err != nil {
		return nil, err
	}
	defer cFileFree(file)

	dir, err := os.MkdirTemp("", "tinyasr")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	wavPath := filepath.Join(dir, "audio.wav")
	if err := utils.AudioToWav(req.GetDst(), wavPath); err != nil {
		return nil, fmt.Errorf("tinyasr: convert audio: %w", err)
	}
	wavFile, err := os.Open(wavPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = wavFile.Close() }()
	dec := wav.NewDecoder(wavFile)
	if !dec.IsValidFile() || dec.BitDepth != 16 || dec.NumChans != 1 || dec.SampleRate != sampleRate {
		return nil, errors.New("tinyasr: audio conversion did not give 16 kHz mono 16-bit WAV")
	}

	result := &pb.TranscriptResult{Language: cFileLang(file)}
	var text strings.Builder
	drain := func() error {
		for {
			if err := ctx.Err(); err != nil {
				return status.FromContextError(err).Err()
			}
			doc := cFileNext(file)
			if doc == "" {
				return nil
			}
			var words []word
			if err := json.Unmarshal([]byte(doc), &words); err != nil {
				return fmt.Errorf("tinyasr: decode result: %w", err)
			}
			if len(words) == 0 {
				continue
			}
			delta := appendText(&text, words)
			result.Segments = append(result.Segments, &pb.TranscriptSegment{
				Id:    int32(len(result.Segments)),
				Start: nanos(words[0].Start),
				End:   nanos(words[len(words)-1].End),
				Text:  strings.TrimSpace(delta),
				Words: protoWords(words),
			})
			if onDelta != nil {
				onDelta(delta)
			}
		}
	}

	buf := &audio.IntBuffer{Data: make([]int, chunkSamples)}
	pcm := make([]float32, chunkSamples)
	var samples int
	for {
		if err := ctx.Err(); err != nil {
			return nil, status.FromContextError(err).Err()
		}
		n, err := dec.PCMBuffer(buf)
		if err != nil {
			return nil, fmt.Errorf("tinyasr: read audio: %w", err)
		}
		if n == 0 {
			break
		}
		for i, v := range buf.Data[:n] {
			pcm[i] = float32(v) / 32768
		}
		samples += n
		cFilePush(file, pcm[:n], uintptr(n))
		if err := drain(); err != nil {
			return nil, err
		}
	}
	cFileFinish(file)
	if err := drain(); err != nil {
		return nil, err
	}
	result.Text = text.String()
	result.Duration = float32(samples) / sampleRate
	return result, nil
}

func (t *TinyASR) AudioTranscription(ctx context.Context, req *pb.TranscriptRequest) (pb.TranscriptResult, error) {
	result, err := t.transcribe(ctx, req, nil)
	if err != nil {
		return pb.TranscriptResult{}, err
	}
	return pb.TranscriptResult{
		Segments: result.Segments,
		Text:     result.Text,
		Language: result.Language,
		Duration: result.Duration,
	}, nil
}

func (t *TinyASR) AudioTranscriptionStream(ctx context.Context, req *pb.TranscriptRequest, results chan *pb.TranscriptStreamResponse) error {
	defer close(results)
	result, err := t.transcribe(ctx, req, func(delta string) {
		results <- &pb.TranscriptStreamResponse{Delta: delta}
	})
	if err != nil {
		return err
	}
	results <- &pb.TranscriptStreamResponse{FinalResult: result}
	return nil
}
