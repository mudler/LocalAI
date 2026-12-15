//go:build linux

package chv

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/sbtest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// SANDBOX_TEST_OLD_IMAGE is a guest image whose agent can not stack a delta
// layer, for the specs of the fallback to a copy.

// sharingBackend is testBackend with shared trees turned on, or as on says.
func sharingBackend(o Options, on *bool) (*Backend, *sharedbase.Sharing) {
	GinkgoHelper()
	img := os.Getenv("SANDBOX_TEST_IMAGE")
	if img == "" {
		Skip("set SANDBOX_TEST_IMAGE to the guest image (name@sha256:... or oci-layout:<dir>@sha256:...)")
	}
	sharing := &sharedbase.Sharing{Enabled: func() bool { return on == nil || *on }}
	dir := shortDir()
	o.StateDir, o.BaseDir, o.Sharing = filepath.Join(dir, "s"), filepath.Join(dir, "b"), sharing
	o.CacheDir, o.NoBwrap = testCache(), os.Getenv("SANDBOX_NO_BWRAP") == "1"
	if o.DefaultImage == "" {
		o.DefaultImage = img
	}
	b, err := New(o)
	Expect(err).ToNot(HaveOccurred())
	return b, sharing
}

// keyedBackend gives every sandbox a store that names its views, so that the
// conformance suite runs on shared trees.
type keyedBackend struct{ *Backend }

func (k keyedBackend) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	spec.Store = sbtest.Keyed(spec.Store)
	return k.Backend.Create(ctx, spec)
}

func (k keyedBackend) Resume(ctx context.Context, ref sandbox.SnapshotRef, env sandbox.Env) (sandbox.Sandbox, error) {
	env.Store = sbtest.Keyed(env.Store)
	return k.Backend.Resume(ctx, ref, env)
}

// treeSum describes every entry below dir: a change of content, mode, size or
// time changes it.
func treeSum(dir string) []string {
	GinkgoHelper()
	var out []string
	Expect(filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%s %v %d %d", strings.TrimPrefix(p, dir), fi.Mode(), fi.Size(), fi.ModTime().UnixNano())
		if fi.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			line += fmt.Sprintf(" %x", sha256.Sum256(b))
		}
		out = append(out, line)
		return nil
	})).To(Succeed())
	return out
}

// sharedProj is a store with a small project and a way to make sandboxes of it.
type sharedProj struct {
	b  *Backend
	st workspace.Store
	v  workspace.View
}

func newSharedProj(b *Backend) sharedProj {
	GinkgoHelper()
	ctx := context.Background()
	p := sharedProj{b: b, st: sbtest.OpenStore()}
	for _, d := range []string{"/proj", "/proj/dir", "/proj/gone"} {
		_, err := p.st.Mkdir(ctx, sbtest.Admin, d)
		Expect(err).ToNot(HaveOccurred())
	}
	p.put("/proj/a.txt", "one")
	p.put("/proj/dir/b.txt", "two")
	p.put("/proj/gone/c.txt", "three")
	v, err := p.st.View(ctx, sbtest.Admin, []workspace.MountRequest{{Path: "/proj", At: "proj", Mode: workspace.ModeWrite}})
	Expect(err).ToNot(HaveOccurred())
	p.v = v
	return p
}

func (p sharedProj) put(path, body string) {
	GinkgoHelper()
	_, err := p.st.Put(context.Background(), sbtest.Admin, path, strings.NewReader(body), workspace.PutOptions{Overwrite: true})
	Expect(err).ToNot(HaveOccurred())
}

func (p sharedProj) rm(path string) {
	GinkgoHelper()
	Expect(p.st.Delete(context.Background(), sbtest.Admin, path)).To(Succeed())
}

func (p sharedProj) create() *sbx {
	GinkgoHelper()
	return p.createWith(sbtest.Keyed(p.st))
}

func (p sharedProj) createWith(st workspace.Store) *sbx {
	GinkgoHelper()
	ctx := context.Background()
	sb, err := p.b.Create(ctx, sandbox.Spec{Env: sandbox.Env{Store: st, Actor: sbtest.Admin}, View: p.v, Memory: 1 << 30, Disk: 1 << 30})
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(func() { _ = sb.Destroy(ctx) })
	return sb.(*sbx)
}

const (
	listAll = `cd /workspace/proj && find . | sort | tr '\n' ' '`
	// hidden fails when the guest can see into the shared tree or the delta.
	hidden = `! ls /run/lower/proj 2>/dev/null && ! cat /run/lower/proj/a.txt 2>/dev/null && ! ls /run/delta/proj 2>/dev/null && echo hidden`
)

var _ = Describe("sandboxes on a shared tree", func() {
	ctx := context.Background()

	Describe("the conformance suite", func() {
		sbtest.RunBackendSuite(func() sandbox.Backend {
			b, sharing := sharingBackend(Options{}, nil)
			DeferCleanup(func() {
				Expect(sharing.Stats().Copied).To(BeZero(), sharing.Stats().Fallback)
			})
			return keyedBackend{b}
		})
	})

	It("see the changes made elsewhere and keep their own layer", func() {
		b, sharing := sharingBackend(Options{}, nil)
		p := newSharedProj(b)
		one := p.create()
		base := one.st.Shared
		Expect(base).ToNot(BeNil())
		p.put("/proj/a.txt", "changed")
		p.put("/proj/dir/new.txt", "new")
		p.rm("/proj/gone")
		two := p.create()
		Expect(two.st.Shared.Dir).To(Equal(base.Dir), "the second sandbox shares the first base")
		now := ". ./a.txt ./dir ./dir/b.txt ./dir/new.txt "
		Expect(sh(two, listAll)).To(Equal(now))
		Expect(sh(two, "cat /workspace/proj/a.txt")).To(Equal("changed"))
		Expect(sh(two, "test ! -e /workspace/proj/gone && test ! -e /workspace/proj/gone/c.txt && echo yes")).To(Equal("yes\n"))
		Expect(sh(two, hidden)).To(Equal("hidden\n"))
		Expect(sh(one, listAll)).To(Equal(". ./a.txt ./dir ./dir/b.txt ./gone ./gone/c.txt "))

		sh(one, "echo mine > /workspace/proj/mine.txt; rm /workspace/proj/dir/b.txt")
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(sh(one, listAll)).To(Equal(". ./a.txt ./dir ./dir/new.txt ./mine.txt "))
		Expect(sh(one, hidden)).To(Equal("hidden\n"))
		Expect(sh(two, listAll)).To(Equal(now))
		Expect(filepath.Join(base.Tree, "proj", "gone", "c.txt")).To(BeARegularFile(), "the base is never written")

		// A folder swapped for another, a file for a folder.
		p.rm("/proj/dir")
		p.rm("/proj/a.txt")
		for _, d := range []string{"/proj/dir", "/proj/a.txt"} {
			_, err := p.st.Mkdir(ctx, sbtest.Admin, d)
			Expect(err).ToNot(HaveOccurred())
		}
		p.put("/proj/dir/other.txt", "o")
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(sh(one, listAll)).To(Equal(". ./a.txt ./dir ./dir/other.txt ./mine.txt "))

		// A refresh builds no base: a large change stays in the delta. A new
		// sandbox builds one, which the next refresh takes; the other sandbox
		// keeps its own.
		p.put("/proj/big.bin", strings.Repeat("x", 33<<20))
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(one.st.Shared.Dir).To(Equal(base.Dir))
		Expect(sh(one, "wc -c < /workspace/proj/big.bin")).To(ContainSubstring("34603008"))
		three := p.create()
		Expect(three.st.Shared.Dir).ToNot(Equal(base.Dir))
		p.put("/proj/late.txt", "late")
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(one.st.Shared.Dir).To(Equal(three.st.Shared.Dir))
		Expect(sh(one, "wc -c < /workspace/proj/big.bin")).To(ContainSubstring("34603008"))
		Expect(sh(two, listAll)).To(Equal(now))

		// A suspended sandbox keeps its base, its processes and open files.
		sh(two, "echo kept > /workspace/proj/kept.txt; cd /workspace/proj; "+
			"nohup sh -c 'exec 3<dir/b.txt; while [ ! -e /tmp/go ]; do sleep 0.1; done; cat <&3 > /tmp/held; cat dir/new.txt > /tmp/later' >/dev/null 2>&1 &")
		ref, err := two.Suspend(ctx)
		Expect(err).ToNot(HaveOccurred())
		b.bases.Collect()
		Expect(base.Tree).To(BeADirectory())
		sb, err := b.Resume(ctx, ref, sandbox.Env{Store: sbtest.Keyed(p.st), Actor: sbtest.Admin})
		Expect(err).ToNot(HaveOccurred())
		Expect(sh(sb, "touch /tmp/go; for i in $(seq 100); do [ -s /tmp/later ] && break; sleep 0.1; done; cat /tmp/held /tmp/later")).To(Equal("twonew"))
		Expect(sh(sb, "cd /workspace/proj && cat kept.txt dir/b.txt dir/new.txt && test ! -e gone && "+
			"echo 3 > /proc/sys/vm/drop_caches 2>/dev/null; cat a.txt")).To(Equal("kept\ntwonewchanged"))
		Expect(sh(sb, hidden)).To(Equal("hidden\n"))
		Expect(sb.Destroy(ctx)).To(Succeed())
		Expect(base.Dir).ToNot(BeADirectory(), "no sandbox uses the first base")
		Expect(sharing.Stats().Copied).To(BeZero(), sharing.Stats().Fallback)
	})

	It("never write to the base", func() {
		b, _ := sharingBackend(Options{}, nil)
		p := newSharedProj(b)
		one, two := p.create(), p.create()
		base := one.st.Shared
		Expect(two.st.Shared.Dir).To(Equal(base.Dir))
		before := treeSum(base.Tree)
		sh(one, `cd /workspace/proj
echo more >> a.txt && chmod 600 dir/b.txt && : > gone/c.txt && ln gone/c.txt hard &&
mv dir moved && rm -rf gone && mkdir gone && echo new > gone/new && touch a.txt
for d in /run/lower /run/delta /run/lower/proj; do
  (echo x > $d/intruder) 2>/dev/null && echo "wrote $d"
  mount -t tmpfs none $d 2>/dev/null && echo "mounted $d"
  umount $d 2>/dev/null && echo "unmounted $d"
done
sync`)
		Expect(sh(one, hidden)).To(Equal("hidden\n"))
		// Nor in a user namespace of its own, where it may mount and unmount.
		Expect(sh(one, `unshare -rm sh -c 'umount -l /run/lower; ls /run/lower/proj' 2>/dev/null
unshare -rm sh -c 'mkdir -p /tmp/peek && mount --bind /run /tmp/peek && ls /tmp/peek/lower/proj' 2>/dev/null
echo end`)).To(Equal("end\n"))
		_, _, err := one.Checkpoint(ctx, "changes")
		Expect(err).ToNot(HaveOccurred())
		Expect(treeSum(base.Tree)).To(Equal(before))
		Expect(sh(two, listAll+" && cat a.txt")).To(Equal(". ./a.txt ./dir ./dir/b.txt ./gone ./gone/c.txt one"))
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(sh(one, listAll)).To(Equal(". ./a.txt ./gone ./gone/new ./hard ./moved ./moved/b.txt "))
		Expect(treeSum(base.Tree)).To(Equal(before))
	})

	It("keep what the guest deleted hidden", func() {
		b, _ := sharingBackend(Options{}, nil)
		p := newSharedProj(b)
		one := p.create()
		sh(one, "rm -r /workspace/proj/gone /workspace/proj/a.txt")
		Expect(one.Refresh(ctx)).To(Succeed())
		two := p.create()
		Expect(two.st.Shared.Dir).To(Equal(one.st.Shared.Dir))
		for _, s := range []*sbx{one, two} {
			Expect(sh(s, listAll)).To(Equal(". ./dir ./dir/b.txt "))
			Expect(sh(s, hidden)).To(Equal("hidden\n"))
		}
		// A second refresh, with nothing new, keeps them hidden.
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(sh(one, listAll)).To(Equal(". ./dir ./dir/b.txt "))
	})

	It("drop purged files", func() {
		b, sharing := sharingBackend(Options{}, nil)
		p := newSharedProj(b)
		one, two := p.create(), p.create()
		old := one.st.Shared
		p.rm("/proj/gone/c.txt")
		_, err := p.st.(workspace.Purger).PurgeAll(ctx, sbtest.Admin, "/proj", false)
		Expect(err).ToNot(HaveOccurred())
		three := p.create()
		Expect(three.st.Shared.Dir).ToNot(Equal(old.Dir), "no new sandbox gets an old base")
		Expect(filepath.Join(three.st.Shared.Tree, "proj", "gone", "c.txt")).ToNot(BeAnExistingFile())
		for _, s := range []*sbx{one, two} {
			Expect(s.Refresh(ctx)).To(Succeed())
			Expect(s.st.Shared.Dir).To(Equal(three.st.Shared.Dir))
			Expect(sh(s, "test ! -e /workspace/proj/gone/c.txt && cat /workspace/proj/a.txt")).To(Equal("one"))
		}
		Expect(old.Dir).ToNot(BeADirectory(), "the last sandbox left the old base")
		Expect(sharing.Stats().Copied).To(BeZero(), sharing.Stats().Fallback)
	})

	It("keep the mode they were made with", func() {
		on := true
		b, _ := sharingBackend(Options{}, &on)
		p := newSharedProj(b)
		shared := p.create()
		on = false
		copied := p.create()
		p.put("/proj/late.txt", "late")
		on = false
		Expect(shared.Refresh(ctx)).To(Succeed())
		Expect(shared.st.Shared).ToNot(BeNil())
		on = true
		Expect(copied.Refresh(ctx)).To(Succeed())
		Expect(copied.st.Shared).To(BeNil())
		for _, s := range []*sbx{shared, copied} {
			Expect(sh(s, "cat /workspace/proj/late.txt")).To(Equal("late"))
		}
	})

	It("copy the files when sharing fails at creation", func() {
		b, sharing := sharingBackend(Options{}, nil)
		p := newSharedProj(b)
		unkeyed := p.createWith(p.st)
		Expect(unkeyed.st.Shared).To(BeNil())
		Expect(sharing.Stats().Fallback).To(ContainSubstring("cannot name the content"))
		Expect(sh(unkeyed, "cat /workspace/proj/a.txt")).To(Equal("one"))
		Expect(unkeyed.Refresh(ctx)).To(Succeed())

		full, fs := sharingBackend(Options{BaseLimits: sharedbase.Options{MaxBytes: 1}}, nil)
		q := newSharedProj(full)
		sb := q.create()
		Expect(sb.st.Shared).To(BeNil())
		Expect(fs.Stats().Fallback).To(ContainSubstring("disk limit"))
		Expect(sh(sb, "cat /workspace/proj/a.txt")).To(Equal("one"))
	})

	It("copy the files at a refresh that can not share", func() {
		b, _ := sharingBackend(Options{}, nil)
		p := newSharedProj(b)
		s := p.create()
		base := s.st.Shared
		sh(s, "echo mine > /workspace/proj/mine.txt")
		p.put("/proj/late.txt", "late")
		s.env.Store = p.st // no view keys any more
		Expect(s.Refresh(ctx)).To(Succeed())
		Expect(s.st.Shared).To(BeNil())
		Expect(sh(s, "cd /workspace/proj && cat late.txt mine.txt")).To(Equal("latemine\n"))
		Expect(filepath.Join(s.dir, deltaDir)).ToNot(BeAnExistingFile())
		b.bases.Collect()
		Expect(filepath.Join(base.Dir, "refs")).To(Or(Not(BeAnExistingFile()), WithTransform(func(d string) []os.DirEntry {
			list, _ := os.ReadDir(d)
			return list
		}, BeEmpty())), "the sandbox released its base")
		Expect(s.Refresh(ctx)).To(Succeed())
	})

	It("finish a refresh that can not read the delta in time", func() {
		b, _ := sharingBackend(Options{}, nil)
		p := newSharedProj(b)
		s := p.create()
		p.put("/proj/late.txt", "late")
		Expect(s.Refresh(sandbox.WithSyncBudget(ctx, time.Nanosecond))).To(Succeed())
		Expect(sh(s, "cat /workspace/proj/late.txt")).To(Equal("late"))
		Expect(s.st.Shared).ToNot(BeNil())
	})

	It("stay usable when the swap of a refresh fails, and are gone when the new guest does not boot", func() {
		b, _ := sharingBackend(Options{}, nil)
		p := newSharedProj(b)
		s := p.create()
		p.put("/proj/late.txt", "late")
		s.hooks.renameFail = func(from, to string) error {
			if strings.HasSuffix(to, "upper.old.ext4") {
				return errors.New("injected")
			}
			return nil
		}
		Expect(s.Refresh(ctx)).To(MatchError(ContainSubstring("injected")))
		Expect(sh(s, listAll+" && cat a.txt")).To(Equal(". ./a.txt ./dir ./dir/b.txt ./gone ./gone/c.txt one"))
		s.hooks.renameFail = nil
		Expect(s.Refresh(ctx)).To(Succeed())
		Expect(sh(s, "cat /workspace/proj/late.txt")).To(Equal("late"))
		s.hooks.bootFail = func() error { return errors.New("no boot") }
		Expect(s.Refresh(ctx)).To(MatchError(sandbox.ErrGone))
		Expect(s.Destroy(ctx)).To(Succeed())
	})

	It("leave no sandbox and no base after a restart", func() {
		b, _ := sharingBackend(Options{}, nil)
		p := newSharedProj(b)
		s := p.create()
		ref, err := s.Suspend(ctx)
		Expect(err).ToNot(HaveOccurred())
		base := s.st.Shared
		// A second Backend in this process keeps the sandboxes and their bases.
		again, err := New(b.opts)
		Expect(err).ToNot(HaveOccurred())
		Expect(again.bases).To(BeIdenticalTo(b.bases))
		Expect(base.Tree).To(BeADirectory())
		// The end of the process: its lock and its cache go.
		forgetProcess(b.opts)
		again, err = New(b.opts)
		Expect(err).ToNot(HaveOccurred())
		Expect(ref.Path).ToNot(BeADirectory())
		Expect(base.Dir).ToNot(BeADirectory())
		p.b = again
		Expect(sh(p.create(), "cat /workspace/proj/a.txt")).To(Equal("one"))
	})

	It("copy the files with a guest image whose agent can not stack the delta", func() {
		old := os.Getenv("SANDBOX_TEST_OLD_IMAGE")
		if old == "" {
			Skip("set SANDBOX_TEST_OLD_IMAGE to a guest image of an earlier release")
		}
		b, sharing := sharingBackend(Options{DefaultImage: old}, nil)
		p := newSharedProj(b)
		for range 2 {
			s := p.create()
			Expect(s.st.Shared).To(BeNil())
			Expect(sh(s, "cat /workspace/proj/a.txt")).To(Equal("one"))
			sh(s, "echo x > /workspace/proj/x.txt")
			Expect(s.Refresh(ctx)).To(Succeed())
		}
		Expect(sharing.Stats()).To(Equal(sharedbase.Stats{Copied: 2, Fallback: errNoDelta.Error()}))
		b.bases.Collect()
	})
})

// forgetProcess drops what this process holds of a state folder and its
// bases, as its end does.
func forgetProcess(o Options) {
	sweptMu.Lock()
	_ = swept[o.StateDir].Close()
	delete(swept, o.StateDir)
	sweptMu.Unlock()
	basesMu.Lock()
	bases[o.BaseDir].Close()
	delete(bases, o.BaseDir)
	basesMu.Unlock()
}
