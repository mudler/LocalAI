package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Captured streams live outside every home and shared mount. The narrow read
// operation derives the private prefix from the invoking actor, not the path.
const OutputPrefix = "/workspace/output/"

type OutputStore interface {
	PutOutput(context.Context, string, string, string, []byte, int64) error
	ReadOutput(context.Context, string, string, string) ([]byte, error)
	ReadOutputPage(context.Context, string, string, string, int64) ([]byte, int64, error)
}

func (s *Service) SetOutputStore(store OutputStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outputs = store
}
func (s *Service) outputStore() OutputStore { s.mu.Lock(); defer s.mu.Unlock(); return s.outputs }

// WithOutputQuota sets the retained byte limit per chat on the add-on owner.
func WithOutputQuota(bytes int64) Option { return func(s *Service) { s.outputQuota = bytes } }

func (s *Service) SaveOutput(ctx context.Context, a workspace.Actor, name string, size int64, src io.Reader) (string, error) {
	if !s.Available() || a.Principal == "" || a.ChatID == "" || !contract.ValidChatOutputName(name) || size < 0 || size > 64<<20 {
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
	key, name, err := s.outputKey(a, guest)
	if err != nil {
		return nil, workspace.Node{}, err
	}
	store := s.outputStore()
	if store == nil {
		return nil, workspace.Node{}, workspace.ErrNotFound
	}
	data, err := store.ReadOutput(ctx, a.Principal, a.ChatID, key)
	if err != nil {
		return nil, workspace.Node{}, err
	}
	return outputReader{bytes.NewReader(data)}, workspace.Node{Name: name, Size: int64(len(data))}, nil
}

func (s *Service) outputKey(a workspace.Actor, guest string) (key, name string, err error) {
	rel, ok := strings.CutPrefix(guest, OutputPrefix)
	id, name, slash := strings.Cut(rel, "/")
	_, err = hex.DecodeString(id)
	if !s.Available() || !ok || !slash || len(id) != 32 || err != nil || !contract.ValidChatOutputName(name) || a.Principal == "" || a.ChatID == "" {
		return "", "", workspace.ErrNotFound
	}
	return id + "-" + name, name, nil
}

// DownloadOutput serves data only after the caller has resolved the chat's actor.
func (s *Service) DownloadOutput(ctx context.Context, a workspace.Actor, path string, w http.ResponseWriter) error {
	r, n, err := s.OpenOutput(ctx, a, path)
	if err != nil {
		return err
	}
	defer r.Close()
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", `attachment; filename="`+n.Name+`"`)
	h.Set("Content-Length", strconv.FormatInt(n.Size, 10))
	_, err = io.Copy(w, r)
	return err
}

type outputReader struct{ *bytes.Reader }

func (outputReader) Close() error { return nil }
func (s *Service) outputPage(ctx context.Context, a workspace.Actor, path string, offset int64) (string, error) {
	key, _, err := s.outputKey(a, path)
	if err != nil {
		return "", err
	}
	store := s.outputStore()
	if store == nil {
		return "", workspace.ErrNotFound
	}
	b, size, err := store.ReadOutputPage(ctx, a.Principal, a.ChatID, key, offset)
	if err != nil {
		return "", err
	}
	if offset+int64(len(b)) < size {
		for i := 0; i < utf8.UTFMax-1 && len(b) > 0 && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
		if len(b) == 0 || !utf8.Valid(b) {
			return "", workspace.ErrInvalid
		}
		return fmt.Sprintf("%s\n[continue with byteOffset %d]", b, offset+int64(len(b))), nil
	}
	if !utf8.Valid(b) {
		return "", workspace.ErrInvalid
	}
	return string(b), nil
}
