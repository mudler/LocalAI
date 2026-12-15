// SPDX-License-Identifier: MIT
package recovery

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"golang.org/x/crypto/argon2"
)

// Bound the authenticated plaintext before parsing it. Never take KDF
// parameters, compression ratios or allocation sizes from an archive.
const (
	PortableLimit    = 64 << 20
	portableMagic    = "LAIP1"
	maxPortableFiles = 32768
)

type portableArchive struct {
	Version   int
	Items     []portableItem
	Bindings  json.RawMessage `json:"bindings,omitempty"`
	Omissions []string
}

type portableItem struct {
	ID      string
	Package PackageFacts
	Data    *contract.DataSettings
	Policy  json.RawMessage
	Files   []portableFile
}

type portableFile struct {
	FileEntry
	Content []byte
}

func portableCipher(pass string, salt []byte) (cipher.AEAD, error) {
	key := argon2.IDKey([]byte(pass), salt, 3, 64*1024, 2, 32)
	defer clear(key)
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func sealPortable(a portableArchive, pass string) ([]byte, error) {
	raw, e := json.Marshal(a)
	if e != nil {
		return nil, e
	}
	defer clear(raw)
	salt := make([]byte, 16)
	if _, e = rand.Read(salt); e != nil {
		return nil, e
	}
	c, e := portableCipher(pass, salt)
	if e != nil {
		return nil, e
	}
	header := append([]byte(portableMagic), salt...)
	if len(header)+len(raw)+c.Overhead() > PortableLimit {
		return nil, ErrInsufficientStorage
	}
	return c.Seal(header, nil, raw, header), nil
}

func openPortable(data []byte, pass string) (portableArchive, error) {
	var a portableArchive
	n := len(portableMagic) + 16
	if len(data) > PortableLimit || len(data) < n+28 || !bytes.HasPrefix(data, []byte(portableMagic)) {
		return a, ErrBackupCorrupt
	}
	c, e := portableCipher(pass, data[len(portableMagic):n])
	if e != nil {
		return a, e
	}
	raw, e := c.Open(nil, nil, data[n:], data[:n])
	if e != nil {
		return a, ErrBackupCorrupt
	}
	defer clear(raw)
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&a) != nil || decoder.Decode(new(any)) != io.EOF || a.Version != 1 {
		return a, ErrBackupCorrupt
	}
	return a, nil
}

func portableHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func portablePath(name string) bool {
	if len(name) > 1024 || name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || !filepath.IsLocal(name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.TrimRight(part, " .") != part || len(part) > 255 || scratchDir(part) {
			return false
		}
	}
	return true
}

func (r *Recovery) capturePortable(ctx context.Context, id string, info Info, remaining *int64) (portableItem, error) {
	item := portableItem{ID: id, Package: factsOf(info), Data: info.Receipt.Manifest.Data}
	state, e := r.cfg.Policy.Export(ctx, id)
	if e != nil {
		return item, e
	}
	item.Policy = state.Policy
	dir := r.dataDir(id)
	st, e := os.Lstat(dir)
	if errors.Is(e, fs.ErrNotExist) {
		return item, nil
	}
	if e != nil || !st.IsDir() {
		return item, ErrInvalid
	}
	cache := newCacheSet(item.Data.CachePaths())
	size, e := sizeOf(dir, cache)
	if e != nil {
		return item, e
	}
	if size > *remaining {
		return item, ErrInsufficientStorage
	}
	tmp, e := os.MkdirTemp(r.cfg.Root, ".portable-")
	if e != nil {
		return item, e
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	plain := func(file, name string) error {
		if !portablePath(name) || len(item.Files) >= maxPortableFiles {
			return ErrInvalid
		}
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		b, err := io.ReadAll(io.LimitReader(f, *remaining+1))
		if err != nil {
			return err
		}
		n := int64(len(b))
		if n > *remaining {
			return ErrInsufficientStorage
		}
		*remaining -= n
		item.Files = append(item.Files, portableFile{FileEntry{Path: name, Size: n, SHA256: portableHash(b)}, b})
		return nil
	}
	files, skipped, e := copyDataWith(ctx, dir, tmp, "", cache, func() error { return r.hook("copy-file") }, plain)
	if e != nil {
		return item, e
	}
	if skipped > 0 || len(files)+len(item.Files) > maxPortableFiles {
		return item, ErrInvalid
	}
	if e = r.hook("portable-stage"); e != nil {
		return item, e
	}
	if e = describe(ctx, tmp, files); e != nil {
		return item, e
	}
	for _, f := range files {
		if !portablePath(f.Path) || f.Size > *remaining {
			return item, ErrInvalid
		}
		b, e := os.ReadFile(filepath.Join(tmp, f.Path))
		if e != nil {
			return item, e
		}
		*remaining -= int64(len(b))
		item.Files = append(item.Files, portableFile{f, b})
	}
	return item, nil
}
