package p2pshare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	requestTimeout = 30 * time.Second
	chunkTimeout   = 2 * time.Minute
)

// Serve answers the one request of a stream. peer is the peer ID that the
// connection authenticated. It closes conn.
func (m *Manager) Serve(ctx context.Context, conn net.Conn, peer string) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(requestTimeout))
	var req Request
	if err := readFrame(conn, maxRequest, &req); err != nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	if req.Op == OpShares {
		offered := []Offered{}
		for _, s := range m.Visible(peer) {
			offered = append(offered, Offered{ID: s.ID, Name: s.Name, Access: s.Access})
		}
		_ = writeFrame(conn, Response{OK: true, Shares: offered})
		return
	}
	share, release, ok := m.admit(conn, peer, req.Share)
	if !ok {
		_ = writeFrame(conn, Response{Code: CodeShareGone, Error: "no such share"})
		return
	}
	defer release()
	if share.Kind != KindPath {
		_ = writeFrame(conn, Response{Code: CodeShareGone, Error: "no such share"})
		return
	}
	root, err := os.OpenRoot(filepath.Join(m.rootReal, filepath.FromSlash(share.Path)))
	if err != nil {
		_ = writeFrame(conn, Response{Code: CodeShareGone, Error: "the folder of the share is gone"})
		return
	}
	defer func() { _ = root.Close() }()
	rel := cleanRel(req.Path)
	switch req.Op {
	case OpList:
		_ = writeFrame(conn, list(root, rel))
	case OpStat:
		_ = writeFrame(conn, stat(root, rel))
	case OpRead:
		serveRead(conn, root, rel, req)
	default:
		_ = writeFrame(conn, Response{Code: CodeInvalid, Error: "unknown operation"})
	}
}

func fail(err error) Response {
	if errors.Is(err, fs.ErrNotExist) {
		return Response{Code: CodeNotFound, Error: "not found"}
	}
	// Anything else (a symlink out of the share, a permission) reads as not
	// found: the peer learns nothing about the owner's file system.
	return Response{Code: CodeNotFound, Error: "not found"}
}

func entryOf(name string, fi fs.FileInfo) (Entry, bool) {
	e := Entry{Name: name, Size: fi.Size(), Modified: fi.ModTime().UTC()}
	switch {
	case fi.IsDir():
		e.Kind, e.Size = "dir", 0
	case fi.Mode().IsRegular():
		e.Kind = "file"
		e.ETag = fmt.Sprintf("%x-%x", fi.Size(), fi.ModTime().UnixNano())
	default:
		return Entry{}, false
	}
	return e, true
}

func stat(root *os.Root, rel string) Response {
	fi, err := root.Stat(rel)
	if err != nil {
		return fail(err)
	}
	name := filepath.Base(rel)
	if rel == "." {
		name = ""
	}
	e, ok := entryOf(name, fi)
	if !ok {
		return Response{Code: CodeNotFound, Error: "not found"}
	}
	return Response{OK: true, Entry: &e}
}

func list(root *os.Root, rel string) Response {
	d, err := root.Open(rel)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = d.Close() }()
	if fi, err := d.Stat(); err != nil || !fi.IsDir() {
		return Response{Code: CodeInvalid, Error: "not a folder"}
	}
	des, err := d.ReadDir(-1)
	if err != nil {
		return fail(err)
	}
	out := Response{OK: true, Entries: []Entry{}}
	for _, de := range des {
		// Symlinks and special files are not offered.
		if !de.Type().IsRegular() && !de.IsDir() {
			continue
		}
		fi, err := de.Info()
		if err != nil {
			continue
		}
		if e, ok := entryOf(de.Name(), fi); ok {
			out.Entries = append(out.Entries, e)
		}
	}
	slices.SortFunc(out.Entries, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	if len(out.Entries) > MaxEntries {
		out.Entries, out.Truncated = out.Entries[:MaxEntries], true
	}
	return out
}

func serveRead(conn net.Conn, root *os.Root, rel string, req Request) {
	f, err := root.Open(rel)
	if err != nil {
		_ = writeFrame(conn, fail(err))
		return
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = writeFrame(conn, Response{Code: CodeNotFound, Error: "not found"})
		return
	}
	e, _ := entryOf(filepath.Base(rel), fi)
	if req.Offset < 0 || req.Offset > fi.Size() || req.Length < 0 {
		_ = writeFrame(conn, Response{Code: CodeInvalid, Error: "offset out of range"})
		return
	}
	n := req.Length
	if n == 0 || n > MaxChunk {
		n = MaxChunk
	}
	n = min(n, fi.Size()-req.Offset)
	_ = conn.SetDeadline(time.Now().Add(chunkTimeout))
	if err := writeFrame(conn, Response{OK: true, Entry: &e, Offset: req.Offset, Length: n}); err != nil {
		return
	}
	_, _ = io.Copy(conn, io.NewSectionReader(f, req.Offset, n))
}
