//go:build linux

package gvisor

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/sbtest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

var _ = Describe("sandboxes on a shared tree", func() {
	ctx := context.Background()

	It("see the changes made elsewhere and keep their own layer", func() {
		b, sharing := sharingBackend()
		DeferCleanup(func() { _ = b.Close() })
		st := sbtest.OpenStore()
		mkdir := func(p string) {
			_, err := st.Mkdir(ctx, sbtest.Admin, p)
			Expect(err).ToNot(HaveOccurred())
		}
		put := func(p, body string) {
			_, err := st.Put(ctx, sbtest.Admin, p, strings.NewReader(body), workspace.PutOptions{Overwrite: true})
			Expect(err).ToNot(HaveOccurred())
		}
		mkdir("/proj")
		mkdir("/proj/dir")
		mkdir("/proj/gone")
		put("/proj/a.txt", "one")
		put("/proj/dir/b.txt", "two")
		put("/proj/gone/c.txt", "three")
		v, err := st.View(ctx, sbtest.Admin, []workspace.MountRequest{{Path: "/proj", At: "proj", Mode: workspace.ModeWrite}})
		Expect(err).ToNot(HaveOccurred())
		create := func() *sbx {
			sb, err := b.Create(ctx, sandbox.Spec{Env: sandbox.Env{Store: sbtest.Keyed(st), Actor: sbtest.Admin}, View: v, Memory: 1 << 30, Disk: 1 << 30})
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = sb.Destroy(ctx) })
			return sb.(*sbx)
		}
		one := create()
		base := one.st.Shared
		Expect(base).ToNot(BeNil())
		put("/proj/a.txt", "changed")
		put("/proj/dir/new.txt", "new")
		Expect(st.Delete(ctx, sbtest.Admin, "/proj/gone")).To(Succeed())
		two := create()
		Expect(two.st.Shared.Dir).To(Equal(base.Dir), "the second sandbox shares the first base")
		list := `cd /workspace/proj && find . -type f -o -type d | sort | tr '\n' ' ' && cat a.txt`
		now := ". ./a.txt ./dir ./dir/b.txt ./dir/new.txt changed"
		Expect(sh(two, list)).To(Equal(now))
		Expect(sh(one, list)).To(Equal(". ./a.txt ./dir ./dir/b.txt ./gone ./gone/c.txt one"))

		sh(one, "echo mine > /workspace/proj/mine.txt; rm /workspace/proj/dir/b.txt")
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(sh(one, list)).To(Equal(". ./a.txt ./dir ./dir/new.txt ./mine.txt changed"))
		Expect(sh(two, list)).To(Equal(now))
		Expect(filepath.Join(base.Tree, "proj", "gone", "c.txt")).To(BeARegularFile(), "the base is never written")

		// A folder swapped for another, a file for a folder.
		Expect(st.Delete(ctx, sbtest.Admin, "/proj/dir")).To(Succeed())
		Expect(st.Delete(ctx, sbtest.Admin, "/proj/a.txt")).To(Succeed())
		mkdir("/proj/dir")
		put("/proj/dir/other.txt", "o")
		mkdir("/proj/a.txt")
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(sh(one, "cd /workspace/proj && find . | sort | tr '\\n' ' '")).To(Equal(". ./a.txt ./dir ./dir/other.txt ./mine.txt "))

		// A refresh builds no base: a large change stays in the delta. A new
		// sandbox builds one, which the next refresh takes; the other sandbox
		// keeps its own.
		put("/proj/big.bin", strings.Repeat("x", 33<<20))
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(one.st.Shared.Dir).To(Equal(base.Dir))
		Expect(sh(one, "wc -c < /workspace/proj/big.bin")).To(ContainSubstring("34603008"))
		three := create()
		Expect(three.st.Shared.Dir).ToNot(Equal(base.Dir))
		put("/proj/late.txt", "late")
		Expect(one.Refresh(ctx)).To(Succeed())
		Expect(one.st.Shared.Dir).To(Equal(three.st.Shared.Dir))
		Expect(sh(one, "wc -c < /workspace/proj/big.bin")).To(ContainSubstring("34603008"))
		Expect(sh(two, list)).To(Equal(now))

		// A suspended sandbox keeps its base.
		sh(two, "echo kept > /workspace/proj/kept.txt")
		ref, err := two.Suspend(ctx)
		Expect(err).ToNot(HaveOccurred())
		b.bases.Collect()
		Expect(base.Tree).To(BeADirectory())
		sb, err := b.Resume(ctx, ref, sandbox.Env{Store: sbtest.Keyed(st), Actor: sbtest.Admin})
		Expect(err).ToNot(HaveOccurred())
		Expect(sh(sb, "cat /workspace/proj/kept.txt /workspace/proj/dir/b.txt")).To(Equal("kept\ntwo"))
		Expect(sb.Destroy(ctx)).To(Succeed())
		Expect(base.Dir).ToNot(BeADirectory(), "no sandbox uses the first base")
		Expect(sharing.Stats().Copied).To(BeZero(), sharing.Stats().Fallback)
	})

	// A base holds files as they were when it was built. What has been deleted
	// or replaced since is hidden by the delta, and must be hidden from the
	// guest by every path, not only in /workspace.
	It("keeps what the delta hides away from the processes of the guest", func() {
		b, sharing := sharingBackend()
		DeferCleanup(func() { _ = b.Close() })
		st := sbtest.OpenStore()
		_, err := st.Mkdir(ctx, sbtest.Admin, "/proj")
		Expect(err).ToNot(HaveOccurred())
		put := func(p, body string) {
			_, err := st.Put(ctx, sbtest.Admin, p, strings.NewReader(body), workspace.PutOptions{Overwrite: true})
			Expect(err).ToNot(HaveOccurred())
		}
		put("/proj/deleted.txt", "gone-4f1c")
		put("/proj/replaced.txt", "stale-9a2e")
		v, err := st.View(ctx, sbtest.Admin, []workspace.MountRequest{{Path: "/proj", At: "proj", Mode: workspace.ModeWrite}})
		Expect(err).ToNot(HaveOccurred())
		create := func() *sbx {
			sb, err := b.Create(ctx, sandbox.Spec{Env: sandbox.Env{Store: sbtest.Keyed(st), Actor: sbtest.Admin}, View: v, Memory: 1 << 30, Disk: 1 << 30})
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = sb.Destroy(ctx) })
			return sb.(*sbx)
		}
		one := create()
		Expect(st.Delete(ctx, sbtest.Admin, "/proj/deleted.txt")).To(Succeed())
		put("/proj/replaced.txt", "fresh")
		two := create()
		Expect(two.st.Shared).ToNot(BeNil())
		Expect(two.st.Shared.Dir).To(Equal(one.st.Shared.Dir))
		Expect(filepath.Join(two.st.Shared.Tree, "proj", "deleted.txt")).To(BeARegularFile(), "the base still holds the file")

		Expect(one.Refresh(ctx)).To(Succeed())
		hidden := func(sb sandbox.Sandbox, when string) {
			GinkgoHelper()
			Expect(sh(sb, leakScript)).To(Equal("0\n"), when)
		}
		hidden(two, "after create")
		hidden(one, "after refresh")
		_, _, err = two.Checkpoint(ctx, "a checkpoint")
		Expect(err).ToNot(HaveOccurred())
		hidden(two, "after checkpoint")
		ref, err := two.Suspend(ctx)
		Expect(err).ToNot(HaveOccurred())
		resumed, err := b.Resume(ctx, ref, sandbox.Env{Store: sbtest.Keyed(st), Actor: sbtest.Admin})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = resumed.Destroy(ctx) })
		hidden(resumed, "after resume")
		Expect(resumed.Refresh(ctx)).To(Succeed())
		hidden(resumed, "after resume and refresh")
		Expect(sharing.Stats().Copied).To(BeZero(), sharing.Stats().Fallback)
	})

	// A large delta that takes longer to read than a refresh is given would
	// fail every refresh until another sandbox made a newer base.
	It("finishes a refresh that can not read the delta in time", func() {
		b, sharing := sharingBackend()
		DeferCleanup(func() { _ = b.Close() })
		st := sbtest.OpenStore()
		_, err := st.Mkdir(ctx, sbtest.Admin, "/proj")
		Expect(err).ToNot(HaveOccurred())
		v, err := st.View(ctx, sbtest.Admin, []workspace.MountRequest{{Path: "/proj", At: "proj", Mode: workspace.ModeWrite}})
		Expect(err).ToNot(HaveOccurred())
		sb, err := b.Create(ctx, sandbox.Spec{Env: sandbox.Env{Store: sbtest.Keyed(st), Actor: sbtest.Admin}, View: v, Memory: 1 << 30, Disk: 1 << 30})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = sb.Destroy(ctx) })
		_, err = st.Put(ctx, sbtest.Admin, "/proj/late.txt", strings.NewReader("late"), workspace.PutOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(sb.Refresh(sandbox.WithSyncBudget(ctx, time.Nanosecond))).To(Succeed())
		Expect(sh(sb.(*sbx), "cat /workspace/proj/late.txt")).To(Equal("late"))
		Expect(sb.(*sbx).st.Shared).ToNot(BeNil())
		Expect(sharing.Stats().Copied).To(BeZero())
	})

	It("copies the files when the host names no view", func() {
		b, sharing := sharingBackend()
		DeferCleanup(func() { _ = b.Close() })
		sb, _ := fixture(b, sandbox.Spec{}) // a store without view keys
		Expect(sb.(*sbx).st.Shared).To(BeNil())
		Expect(sharing.Stats().Copied).To(Equal(1))
		sh(sb, "echo x > /workspace/proj/x.txt")
		Expect(sb.Refresh(ctx)).To(Succeed())
	})
})

// leakScript prints every file of the guest that holds the content of a
// deleted or replaced file, by the paths a command has, and then "0" when the
// command can get no other path: no user namespace, in which it could mount,
// and no capability to mount or to take a mount away. The patterns are split
// so that the script does not find itself.
const leakScript = `
grep -rsa --exclude=cmdline -e gone-""4f1c -e stale-""9a2e /run /mnt /tmp /workspace /home
for d in /run/lower /run/delta /mnt/lower /mnt/delta; do umount -l $d 2>/dev/null && echo unmounted $d; done
for p in /run /mnt /; do
	mkdir -p /tmp/copy /tmp/empty
	mount --rbind $p /tmp/copy 2>/dev/null && echo copied $p
	mount -t overlay overlay -o lowerdir=$p:/tmp/empty /tmp/copy 2>/dev/null && echo stacked $p
done
unshare -Ur true 2>/dev/null && echo "made a user namespace"
unshare -Urm true 2>/dev/null && echo "made a mount namespace"
python3 - <<'END'
import ctypes, errno, os, platform, signal, threading
libc = ctypes.CDLL(None, use_errno=True)
clone = {"x86_64": 56, "aarch64": 220}[platform.machine()]
pid = libc.syscall(clone, 0x10000000 | signal.SIGCHLD, 0, 0, 0, 0)  # CLONE_NEWUSER
if pid == 0:
    os._exit(0)
if pid > 0 or ctypes.get_errno() != errno.EPERM:
    print("clone with a user namespace", pid, ctypes.get_errno())
if libc.syscall(435, None, 0) != -1 or ctypes.get_errno() != errno.ENOSYS:
    print("clone3", ctypes.get_errno())
t = threading.Thread(target=os.getpid)  # the C library still makes threads
t.start()
t.join()
END
echo 0
`
