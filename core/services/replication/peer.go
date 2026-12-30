// SPDX-License-Identifier: MIT

package replication

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/fsperm"
	"github.com/mudler/LocalAI/pkg/httpclient"
)

const PeerPath = "/replication/v1/"
const maxResponse = 16 << 20

var (
	errContact = errors.New("cannot reach receiver")
	errPairing = errors.New("receiver rejected pairing token")
)

// The pairing secret is a separate operator-managed file. Never read the
// destination or secret from a model, add-on, request or replicated settings.
func ReadToken(file string) (string, error) {
	if err := fsperm.Check(file); err != nil {
		return "", fmt.Errorf("replication token file must be private: %w", err)
	}
	info, err := os.Stat(file)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 514 {
		return "", ErrInvalid
	}
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return "", ErrInvalid
	}
	if _, err = fsperm.RequirePrivate(file, current); err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(f, 515))
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(b))
	if len(b) > 514 || len(token) < 32 || len(token) > 512 || strings.IndexFunc(token, func(r rune) bool { return r <= 32 || r >= 127 }) != -1 {
		return "", errors.New("replication needs a dedicated token of at least 32 characters")
	}
	return token, nil
}

func CheckURL(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.ForceQuery {
		return errors.New("invalid replication URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return errors.New("replication requires HTTPS outside IP loopback")
	}
	return nil
}

type Peer struct {
	address, token string
	client         *http.Client
}

func NewPeer(address, tokenFile string) (*Peer, error) {
	if err := CheckURL(address); err != nil {
		return nil, err
	}
	token, err := ReadToken(tokenFile)
	if err != nil {
		return nil, err
	}
	return &Peer{strings.TrimRight(address, "/") + PeerPath, token, httpclient.NewWithTimeout(30 * time.Minute)}, nil
}

func (p *Peer) call(ctx context.Context, method, route string, input, output any) error {
	var body io.Reader
	contentType := "application/json"
	if data, ok := input.([]byte); ok {
		contentType = "application/octet-stream"
		body = bytes.NewReader(data)
	} else if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.address+route, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Content-Type", contentType)
	res, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", errContact, err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		switch res.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("%w (HTTP %d)", errPairing, res.StatusCode)
		case http.StatusUnprocessableEntity:
			return ErrCorrupt
		case http.StatusConflict:
			return ErrMissing
		case http.StatusUpgradeRequired:
			return ErrUnsupported
		default:
			return fmt.Errorf("replica returned HTTP %d", res.StatusCode)
		}
	}
	if len(raw) > maxResponse || res.Header.Get("LocalAI-Replication") != "1" {
		return ErrUnsupported
	}
	if output != nil {
		return json.Unmarshal(raw, output)
	}
	return nil
}

func (p *Peer) Missing(ctx context.Context, keys []string) ([]string, error) {
	var out []string
	err := p.call(ctx, http.MethodPost, "missing", keys, &out)
	return out, err
}

func (p *Peer) Put(ctx context.Context, key string, data []byte) error {
	if !validHash.MatchString(key) {
		return ErrInvalid
	}
	return p.call(ctx, http.MethodPut, "objects/"+key, data, nil)
}

func (p *Peer) Commit(ctx context.Context, m Manifest) (Receipt, error) {
	var out Receipt
	err := p.call(ctx, http.MethodPost, "commit", m, &out)
	return out, err
}

func (p *Peer) Activate(ctx context.Context, set RecoverySet) error {
	expected, err := set.checksum()
	if err != nil {
		return err
	}
	var ack string
	if err := p.call(ctx, http.MethodPost, "activate", set, &ack); err != nil {
		return err
	}
	if ack != expected {
		return ErrCorrupt
	}
	return nil
}

func (p *Peer) Verify(ctx context.Context, dataset, id string) (Receipt, error) {
	var out Receipt
	err := p.call(ctx, http.MethodPost, "verify", verifyRequest{dataset, id}, &out)
	return out, err
}

func (p *Peer) History(ctx context.Context, dataset string) ([]Receipt, error) {
	var out []Receipt
	err := p.call(ctx, http.MethodGet, "history?dataset="+url.QueryEscape(dataset), nil, &out)
	return out, err
}

type verifyRequest struct {
	Dataset string `json:"dataset"`
	ID      string `json:"id"`
}

func readBody(w http.ResponseWriter, r *http.Request, limit int64, dst any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}

func (s *Store) handle(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	action := strings.TrimPrefix(r.URL.Path, PeerPath)
	switch {
	case r.Method == http.MethodPost && action == "missing":
		var keys []string
		if err := readBody(w, r, 128<<10, &keys); err != nil {
			return nil, err
		}
		return s.Missing(ctx, keys)
	case r.Method == http.MethodPut && strings.HasPrefix(action, "objects/"):
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ChunkSize))
		if err != nil {
			return nil, ErrInvalid
		}
		return nil, s.Put(ctx, strings.TrimPrefix(action, "objects/"), data)
	case r.Method == http.MethodPost && action == "commit":
		var m Manifest
		if err := readBody(w, r, maxManifest, &m); err != nil {
			return nil, err
		}
		return s.Commit(ctx, m)
	case r.Method == http.MethodPost && action == "activate":
		var set RecoverySet
		if err := readBody(w, r, 4<<20, &set); err != nil {
			return nil, err
		}
		if err := s.Activate(ctx, set); err != nil {
			return nil, err
		}
		return set.checksum()
	case r.Method == http.MethodPost && action == "verify":
		var req verifyRequest
		if err := readBody(w, r, 2048, &req); err != nil {
			return nil, err
		}
		return s.Verify(ctx, req.Dataset, req.ID)
	case r.Method == http.MethodGet && action == "current":
		return s.Current(ctx)
	case r.Method == http.MethodGet && action == "latest":
		return s.Latest(ctx, r.URL.Query().Get("dataset"))
	case r.Method == http.MethodGet && action == "history":
		points, err := s.History(ctx, r.URL.Query().Get("dataset"))
		// Bound the remote response. The offline list includes the full history.
		if len(points) > 250 {
			points = points[:250]
		}
		return points, err
	}
	return nil, ErrInvalid
}

// Handler has no dependency on the primary's account database. A receiver
// must not start application workers or accept credentials copied from it.
func (s *Store) Handler(token string) http.Handler {
	slots := make(chan struct{}, 4)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(token) < 32 || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(r.URL.Path, PeerPath) {
			http.NotFound(w, r)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("LocalAI-Replication", "1")
		out, err := s.handle(w, r)
		if err != nil {
			code := http.StatusInternalServerError
			switch {
			case errors.Is(err, ErrInvalid):
				code = http.StatusBadRequest
			case errors.Is(err, ErrMissing):
				code = http.StatusConflict
			case errors.Is(err, ErrCorrupt):
				code = http.StatusUnprocessableEntity
			case errors.Is(err, ErrUnsupported):
				code = http.StatusUpgradeRequired
			}
			http.Error(w, http.StatusText(code), code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}

func (p *Peer) Latest(ctx context.Context, id string) (Receipt, error) {
	var out Receipt
	err := p.call(ctx, http.MethodGet, "latest?dataset="+url.QueryEscape(id), nil, &out)
	return out, err
}
