package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Captured streams live outside every home and shared mount. The narrow read
// operation derives the private prefix from the invoking actor, not the path.
const OutputPrefix = "/workspace/output/"

type OutputStore interface {
	PutOutput(context.Context, string, string, string, []byte, int64) error
	ReadOutput(context.Context, string, string, string) ([]byte, error)
}

func (s *Service) SetOutputStore(store OutputStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outputs = store
}
func (s *Service) outputStore() OutputStore { s.mu.Lock(); defer s.mu.Unlock(); return s.outputs }
func outputName(name string) bool           { return name == "stdout.txt" || name == "stderr.txt" }

// WithOutputQuota sets the retained byte limit per chat on the add-on owner.
func WithOutputQuota(bytes int64) Option { return func(s *Service) { s.outputQuota = bytes } }

func (s *Service) SaveOutput(ctx context.Context, a workspace.Actor, name string, size int64, src io.Reader) (string, error) {
	if !s.Available() || a.Principal == "" || a.ChatID == "" || !outputName(name) || size <= 0 || size > 64<<20 {
		return "", workspace.ErrInvalid
	}
	s.outputMu.Lock()
	defer s.outputMu.Unlock()
	store := s.outputStore()
	if store == nil {
		return "", workspace.ErrInvalid
	}
	quota := s.outputQuota
	if quota <= 0 {
		quota = 64 << 20
	}
	if size > quota {
		return "", workspace.ErrTooLarge
	}
	verified, err := io.ReadAll(io.LimitReader(src, size+1))
	if err != nil {
		return "", err
	}
	if int64(len(verified)) < size {
		return "", io.ErrUnexpectedEOF
	}
	if int64(len(verified)) > size {
		return "", workspace.ErrTooLarge
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	var id [16]byte
	rand.Read(id[:])
	rel := hex.EncodeToString(id[:]) + "/" + name
	if err := store.PutOutput(ctx, a.Principal, a.ChatID, hex.EncodeToString(id[:])+"-"+name, verified, quota); err != nil {
		return "", err
	}
	return OutputPrefix + rel, nil
}
func (s *Service) OpenOutput(ctx context.Context, a workspace.Actor, guest string) (io.ReadSeekCloser, workspace.Node, error) {
	rel, ok := strings.CutPrefix(guest, OutputPrefix)
	id, name, slash := strings.Cut(rel, "/")
	_, err := hex.DecodeString(id)
	if !s.Available() || !ok || !slash || len(id) != 32 || err != nil || !outputName(name) || a.Principal == "" || a.ChatID == "" {
		return nil, workspace.Node{}, workspace.ErrNotFound
	}
	store := s.outputStore()
	if store == nil {
		return nil, workspace.Node{}, workspace.ErrNotFound
	}
	data, err := store.ReadOutput(ctx, a.Principal, a.ChatID, id+"-"+name)
	if err != nil {
		return nil, workspace.Node{}, err
	}
	return outputReader{bytes.NewReader(data)}, workspace.Node{Name: name, Size: int64(len(data))}, nil
}

type outputReader struct{ *bytes.Reader }

func (outputReader) Close() error { return nil }
func (s *Service) outputPage(ctx context.Context, a workspace.Actor, path string, offset int64) (string, error) {
	r, n, err := s.OpenOutput(ctx, a, path)
	if err != nil {
		return "", err
	}
	defer r.Close()
	if offset < 0 || offset > n.Size {
		return "", workspace.ErrInvalid
	}
	if _, err = r.Seek(offset, io.SeekStart); err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(r, 1536))
	if err != nil {
		return "", err
	}
	if offset+int64(len(b)) < n.Size {
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1]
		}
		if len(b) == 0 {
			return "", workspace.ErrInvalid
		}
		return fmt.Sprintf("%s\n[continue with byteOffset %d]", b, offset+int64(len(b))), nil
	}
	return string(b), nil
}
