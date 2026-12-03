//go:build linux

package gvisor

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox/ociimage"
)

// guestImage is an unpacked image in the cache.
type guestImage struct {
	Ref  string   // the reference it came from, with digest
	Root string   // the root folder, mounted read-only in the sandbox
	Env  []string // the image config environment
}

// maxUnpackBytes bounds the file content that one unpack writes to the cache.
var maxUnpackBytes int64 = 16 << 30

// maxUnpackEntries bounds the number of tar entries of one unpack, so a layer
// of millions of empty files, links or folders cannot use up the inodes.
var maxUnpackEntries = 5_000_000

// archiveName is the saved image in a cache folder: the flattened layer tar.
// It is one regular file, so a backup and a restore keep it exactly, which
// they would not do for the unpacked tree with its links and modes.
const archiveName = "rootfs.tar.gz"

// treeMarker marks an unpacked tree as complete.
const treeMarker = "complete"

// image returns the unpacked image for ref. It pulls the image into CacheDir
// when it is not there (ociimage.PrepareTar), and unpacks it into UnpackDir
// when the tree is not there, which needs no network.
func (b *Backend) image(ctx context.Context, ref string) (guestImage, error) {
	if ref == "" {
		ref = b.opts.DefaultImage
	}
	if ref == "" {
		return guestImage{}, errors.New("gvisor: no image: set Spec.Image or Options.DefaultImage")
	}
	// A folder with no archive was written before images were saved this way.
	// Its tree may have lost its links in a restore, so it is pulled again.
	if !b.ImageCached(ctx, ref) {
		if err := ociimage.Forget(ctx, b.opts.CacheDir, ref); err != nil {
			return guestImage{}, fmt.Errorf("gvisor: %w", err)
		}
	}
	dir, env, err := ociimage.PrepareTar(ctx, b.opts.CacheDir, ref, saveArchive)
	if err != nil {
		return guestImage{}, fmt.Errorf("gvisor: %w", err)
	}
	tree, err := b.tree(ctx, dir)
	if err != nil {
		// An image that cannot be unpacked must not count as cached.
		if ctx.Err() == nil {
			_ = ociimage.Forget(ctx, b.opts.CacheDir, ref)
		}
		return guestImage{}, fmt.Errorf("gvisor: unpack %s: %w", ref, err)
	}
	return guestImage{Ref: ref, Root: filepath.Join(tree, "rootfs"), Env: env}, nil
}

// saveArchive writes the flattened layer tar r to dir. The size bound only
// stops a runaway stream; unpack applies the exact limits.
func saveArchive(r io.Reader, dir string) (err error) {
	f, err := os.OpenFile(filepath.Join(dir, archiveName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- a path the add-on builds under its own data folder
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	z, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		return err
	}
	limit := 2 * maxUnpackBytes
	n, err := io.Copy(z, io.LimitReader(r, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("the image is larger than %d bytes", maxUnpackBytes)
	}
	if err := z.Close(); err != nil {
		return err
	}
	return f.Sync()
}

// tree returns the folder under UnpackDir that holds the unpacked image of
// the cache folder dir, and fills it when it is not complete.
func (b *Backend) tree(ctx context.Context, dir string) (string, error) {
	key := filepath.Base(dir)
	tree := filepath.Join(b.unpackDir(), key)
	marker := filepath.Join(tree, treeMarker)
	if _, err := os.Stat(marker); err == nil {
		return tree, nil
	}
	if err := os.MkdirAll(b.unpackDir(), 0o700); err != nil {
		return "", err
	}
	unlock, err := lockFile(ctx, filepath.Join(b.unpackDir(), key+".lock"))
	if err != nil {
		return "", err
	}
	defer unlock()
	if _, err := os.Stat(marker); err == nil { // unpacked while we waited
		return tree, nil
	}
	if err := ociimage.RemoveTree(tree); err != nil {
		return "", err
	}
	if err := os.Mkdir(tree, 0o700); err != nil {
		return "", err
	}
	f, err := os.Open(filepath.Join(dir, archiveName)) // #nosec G304 -- a path the add-on builds under its own data folder
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	z, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	if err := unpack(z, tree); err != nil {
		return "", err
	}
	return tree, ociimage.WriteSync(marker, nil)
}

func (b *Backend) unpackDir() string {
	if b.opts.UnpackDir != "" {
		return b.opts.UnpackDir
	}
	return b.opts.CacheDir + "-unpacked"
}

// unpack writes the flattened layer tar r into dir/rootfs as the calling
// user. Every file belongs to that user, which the sandbox maps to uid 1000.
// Setuid and setgid bits are dropped, device nodes and fifos are skipped,
// symlinks and hard links are kept. All writes go through an os.Root, so an
// entry can never leave the folder, even through a symlink that an earlier
// entry made. os.OpenRoot, Root.OpenFile and Root.Mkdir need Go 1.24; the
// methods MkdirAll, RemoveAll, Chmod, Symlink and Link need Go 1.25 (the
// module requires go 1.25.0).
func unpack(r io.Reader, dir string) (err error) {
	rootDir := filepath.Join(dir, "rootfs")
	// #nosec G301 -- the root folder of the guest image, readable by the guest user
	if err := os.Mkdir(rootDir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	// A failed unpack leaves nothing behind that cannot be removed.
	defer func() {
		if err != nil {
			_ = ociimage.RemoveTree(rootDir)
		}
	}()
	type dirMode struct {
		name string
		mode fs.FileMode
	}
	var dirs []dirMode
	var total int64
	var entries int
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if entries++; entries > maxUnpackEntries {
			return fmt.Errorf("the image has more than %d entries", maxUnpackEntries)
		}
		if err := ociimage.CheckEntryName(h.Name); err != nil {
			return err
		}
		name := path.Clean(strings.TrimPrefix(h.Name, "./"))
		if name == "." {
			dirs = append(dirs, dirMode{".", entryMode(h)})
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o700); err != nil {
				return err
			}
			dirs = append(dirs, dirMode{name, entryMode(h)})
		case tar.TypeReg:
			if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
				return err
			}
			if err := root.RemoveAll(name); err != nil {
				return err
			}
			f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			n, err := io.Copy(f, io.LimitReader(tr, maxUnpackBytes-total+1))
			total += n
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
			if total > maxUnpackBytes {
				return fmt.Errorf("the image is larger than %d bytes", maxUnpackBytes)
			}
			if err := root.Chmod(name, entryMode(h)); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
				return err
			}
			if err := root.RemoveAll(name); err != nil {
				return err
			}
			if err := root.Symlink(h.Linkname, name); err != nil {
				return err
			}
		case tar.TypeLink:
			if err := ociimage.CheckEntryName(h.Linkname); err != nil {
				return err
			}
			if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
				return err
			}
			if err := root.RemoveAll(name); err != nil {
				return err
			}
			if err := root.Link(path.Clean(strings.TrimPrefix(h.Linkname, "./")), name); err != nil {
				return err
			}
		default:
			// Device nodes and fifos: the sandbox has its own /dev, and an
			// unprivileged user cannot make device nodes.
		}
	}
	// The folders the host binds into the sandbox must exist: the root is
	// read-only, so runsc cannot make them.
	for _, d := range []string{"mnt/lower", "mnt/upper", "mnt/ctl"} {
		if err := root.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	// Set the folder modes last and deepest first, so a read-only folder in
	// the image did not block the writes into it.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i].name) > len(dirs[j].name) })
	// A later entry may have replaced a folder by a file or a symlink; Chmod
	// follows symlinks inside the root, so only real folders are touched.
	for _, d := range dirs {
		st, err := root.Lstat(d.name)
		if err != nil {
			return err
		}
		if !st.IsDir() {
			continue
		}
		if err := root.Chmod(d.name, d.mode); err != nil {
			return err
		}
	}
	return nil
}

// entryMode is the mode of a tar entry without setuid and setgid.
func entryMode(h *tar.Header) fs.FileMode {
	m := fs.FileMode(h.Mode & 0o777)
	if h.Mode&0o1000 != 0 {
		m |= fs.ModeSticky
	}
	return m
}

// ImageCached says whether ref is saved in the cache. The tree may still have
// to be unpacked from it, which happens when a sandbox is made.
func (b *Backend) ImageCached(ctx context.Context, ref string) bool {
	digest, _, err := ociimage.Resolve(ctx, ref)
	if err != nil || !ociimage.Cached(ctx, b.opts.CacheDir, ref) {
		return false
	}
	_, err = os.Stat(filepath.Join(b.opts.CacheDir, ociimage.Key(digest), archiveName))
	return err == nil
}

// PrepareImage pulls and unpacks ref, so that a sandbox made later starts
// without waiting for it.
func (b *Backend) PrepareImage(ctx context.Context, ref string) error {
	_, err := b.image(ctx, ref)
	return err
}

// ForgetImage deletes the saved and the unpacked image of ref.
func (b *Backend) ForgetImage(ctx context.Context, ref string) error {
	return errors.Join(ociimage.Forget(ctx, b.unpackDir(), ref), ociimage.Forget(ctx, b.opts.CacheDir, ref))
}
