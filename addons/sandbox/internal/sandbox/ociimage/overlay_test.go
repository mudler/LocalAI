package ociimage

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type te struct {
	name, body, link string
	typ              byte
}

func file(name, body string) te { return te{name: name, body: body, typ: tar.TypeReg} }
func dir(name string) te        { return te{name: name, typ: tar.TypeDir} }
func sym(name, to string) te    { return te{name: name, link: to, typ: tar.TypeSymlink} }
func hard(name, to string) te   { return te{name: name, link: to, typ: tar.TypeLink} }

func tarBytes(entries []te) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		Expect(tw.WriteHeader(&tar.Header{Name: e.name, Linkname: e.link, Typeflag: e.typ, Mode: 0o755, Size: int64(len(e.body))})).To(Succeed())
		_, err := io.WriteString(tw, e.body)
		Expect(err).NotTo(HaveOccurred())
	}
	Expect(tw.Close()).To(Succeed())
	return buf.Bytes()
}

func rawImage(arch string, blobs ...[]byte) v1.Image {
	img := empty.Image
	img, err := mutate.ConfigFile(img, &v1.ConfigFile{OS: "linux", Architecture: arch,
		Config: v1.Config{Env: []string{"FROM_CUSTOM=1"}}, RootFS: v1.RootFS{Type: "layers"}})
	Expect(err).NotTo(HaveOccurred())
	for _, b := range blobs {
		l, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil })
		Expect(err).NotTo(HaveOccurred())
		img, err = mutate.AppendLayers(img, l)
		Expect(err).NotTo(HaveOccurred())
	}
	return img
}

func layoutOf(entries []te) string {
	d, h := writeLayout(rawImage(runtime.GOARCH, tarBytes(entries)))
	return refOf(d, h)
}

const passwd = "root:x:0:0::/root:/bin/sh\nagent:x:1000:1000::/home/agent:/bin/bash\n"

func baseEntries() []te {
	return []te{
		sym("sbin", "usr/sbin"), file("usr/sbin/sandbox-agent", "new-agent"),
		// A child before its folder, as a flattened multi-layer image can have it.
		file("usr/local/lib/localai/document-skills/run", "helper"),
		file("boot/vmlinux", "new-kernel"),
		hard("usr/local/lib/localai/alias", "usr/local/lib/localai/manifest.json"),
		file("usr/local/lib/localai/manifest.json", "{}"),
		file("usr/share/base-only", "base userland"),
	}
}

func customEntries() []te {
	return []te{
		sym("sbin", "usr/sbin"), sym("bin", "usr/bin"),
		dir("usr/"), dir("usr/sbin/"),
		file("usr/sbin/sandbox-agent", "old-agent"), file("boot/vmlinux", "old-kernel"),
		hard("opt/agent-link", "usr/sbin/sandbox-agent"), hard("opt/agent-link-2", "opt/agent-link"),
		file("usr/local/lib/localai/stale", "stale"),
		file("etc/passwd", passwd), dir("home/agent/"), file("usr/bin/bash", "bash"),
		file("opt/tool", "tool"),
	}
}

// without drops the entry name.
func without(es []te, name string) []te {
	var out []te
	for _, e := range es {
		if e.name != name {
			out = append(out, e)
		}
	}
	return out
}

type seen struct {
	typ        byte
	link, body string
}

func prepareTree(ref string) (map[string]seen, []string, string, error) {
	tree := map[string]seen{}
	cache := GinkgoT().TempDir()
	_, env, err := PrepareTar(context.Background(), cache, ref, func(r io.Reader, _ string) error {
		tr := tar.NewReader(r)
		for {
			h, err := tr.Next()
			if errors.Is(err, io.EOF) {
				return nil // as the backends do: stop at the end of the archive
			}
			if err != nil {
				return err
			}
			b, err := io.ReadAll(tr)
			if err != nil {
				return err
			}
			name := strings.TrimSuffix(h.Name, "/")
			Expect(tree).NotTo(HaveKey(name), "written twice")
			if h.Typeflag == tar.TypeLink {
				Expect(tree).To(HaveKey(h.Linkname), "link before its target")
			}
			tree[name] = seen{typ: h.Typeflag, link: h.Linkname, body: string(b)}
		}
	})
	return tree, env, cache, err
}

var _ = Describe("an overlay image", func() {
	It("puts the release's agent, kernel and helpers over the custom image", func() {
		tree, env, _, err := prepareTree(OverlayRef(layoutOf(baseEntries()), layoutOf(customEntries())))
		Expect(err).NotTo(HaveOccurred())
		Expect(tree["sbin"]).To(Equal(seen{typ: tar.TypeSymlink, link: "usr/sbin"}))
		Expect(tree["usr/sbin/sandbox-agent"].body).To(Equal("new-agent"))
		Expect(tree["boot/vmlinux"].body).To(Equal("new-kernel"))
		Expect(tree["usr/local/lib/localai/manifest.json"].body).To(Equal("{}"))
		Expect(tree["usr/local/lib/localai/document-skills/run"].body).To(Equal("helper"))
		Expect(tree["usr/local/lib/localai/alias"].typ).To(Equal(byte(tar.TypeLink)))
		for _, d := range []string{"boot", "usr/local", "usr/local/lib", "usr/local/lib/localai"} {
			Expect(tree[d].typ).To(Equal(byte(tar.TypeDir)), d)
		}
		Expect(tree["opt/tool"].body).To(Equal("tool"))
		for _, gone := range []string{"usr/local/lib/localai/stale", "opt/agent-link", "opt/agent-link-2", "usr/share/base-only", "sbin/sandbox-agent"} {
			Expect(tree).NotTo(HaveKey(gone))
		}
		Expect(env).To(Equal([]string{"FROM_CUSTOM=1"}))
	})

	It("writes the agent to /sbin when the custom image has not merged /usr", func() {
		custom := without(customEntries(), "sbin")
		tree, _, _, err := prepareTree(OverlayRef(layoutOf(baseEntries()), layoutOf(custom)))
		Expect(err).NotTo(HaveOccurred())
		Expect(tree["sbin/sandbox-agent"].body).To(Equal("new-agent"))
		Expect(tree).NotTo(HaveKey("usr/sbin/sandbox-agent"))
	})

	DescribeTable("refuses a custom image that lacks a requirement",
		func(change func([]te) []te, want string) {
			_, _, cache, err := prepareTree(OverlayRef(layoutOf(baseEntries()), layoutOf(change(customEntries()))))
			Expect(err).To(MatchError(ContainSubstring(want)))
			assertNoCacheEntry(cache)
		},
		Entry("no passwd", func(e []te) []te { return without(e, "etc/passwd") }, `the image has no user "agent" with uid 1000 and home /home/agent`),
		Entry("another uid", func(e []te) []te {
			return append(without(e, "etc/passwd"), file("etc/passwd", "agent:x:1001:1001::/home/agent:/bin/bash\n"))
		}, `the image has no user "agent" with uid 1000 and home /home/agent`),
		Entry("no home", func(e []te) []te { return without(e, "home/agent/") }, "the image has no /home/agent folder"),
		Entry("no bash", func(e []te) []te { return without(e, "usr/bin/bash") }, "the image has no bash"),
		Entry("a symlinked /boot", func(e []te) []te { return append(without(e, "boot/vmlinux"), sym("boot", "opt")) }, "at /boot, where a folder is needed"),
		Entry("symlinked helpers", func(e []te) []te {
			return append(without(e, "usr/local/lib/localai/stale"), sym("usr/local/lib/localai", "/opt"))
		}, "at /usr/local/lib/localai, where a folder is needed"),
		Entry("a symlinked parent", func(e []te) []te {
			return append(without(e, "usr/local/lib/localai/stale"), sym("usr/local/lib", "/opt"))
		}, "at /usr/local/lib, where a folder is needed"),
		Entry("/sbin linked elsewhere", func(e []te) []te { return append(without(e, "sbin"), sym("sbin", "opt")) }, "at /sbin, where a folder is needed"),
		Entry("an entry that leaves the image", func(e []te) []te { return append(e, file("../evil", "x")) }, "unsafe entry name"),
		Entry("a hard link that leaves the image", func(e []te) []te { return append(e, hard("h", "/../evil")) }, "unsafe entry name"),
	)

	DescribeTable("refuses a base image that lacks a path",
		func(drop, want string) {
			base := without(without(baseEntries(), drop), "usr/local/lib/localai/alias")
			if drop == "usr/local/lib/localai" {
				base = without(without(base, drop+"/manifest.json"), drop+"/document-skills/run")
			}
			_, _, cache, err := prepareTree(OverlayRef(layoutOf(base), layoutOf(customEntries())))
			Expect(err).To(MatchError(ContainSubstring("the release's base image has no /" + want)))
			assertNoCacheEntry(cache)
		},
		Entry("agent", "usr/sbin/sandbox-agent", "sbin/sandbox-agent"),
		Entry("kernel", "boot/vmlinux", "boot/vmlinux"),
		Entry("helpers", "usr/local/lib/localai", "usr/local/lib/localai"),
	)

	// A layer that fails after some entries: mutate.Extract still ends the
	// archive, so only a reader that goes past the end sees the error.
	DescribeTable("fails when a layer of an input breaks",
		func(breakBase bool) {
			broken := func(es []te) string {
				good := tarBytes(es)
				bad := append(tarBytes([]te{file("extra", "x")})[:1024], bytes.Repeat([]byte{'z'}, 512)...)
				d, h := writeLayout(rawImage(runtime.GOARCH, bad, good))
				return refOf(d, h)
			}
			base, custom := layoutOf(baseEntries()), layoutOf(customEntries())
			if breakBase {
				base = broken(baseEntries())
			} else {
				custom = broken(customEntries())
			}
			_, _, cache, err := prepareTree(OverlayRef(base, custom))
			Expect(err).To(MatchError(ContainSubstring("invalid tar header")))
			assertNoCacheEntry(cache)
		},
		Entry("base", true),
		Entry("custom", false),
	)

	It("refuses an image of another architecture", func() {
		other := "riscv64"
		d, h := writeLayout(rawImage(other, tarBytes(customEntries())))
		_, _, cache, err := prepareTree(OverlayRef(layoutOf(baseEntries()), refOf(d, h)))
		Expect(err).To(MatchError(ContainSubstring("the image is for linux/riscv64, this host needs linux/" + runtime.GOARCH)))
		assertNoCacheEntry(cache)
	})

	It("has a digest from both inputs and a size from both images", func() {
		base, custom := layoutOf(baseEntries()), layoutOf(customEntries())
		other := layoutOf(append(customEntries(), file("opt/more", "x")))
		digest := func(ref string) string {
			d, _, err := Resolve(context.Background(), ref)
			Expect(err).NotTo(HaveOccurred())
			return d
		}
		want := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(digest(base)+"\n"+digest(custom))))
		Expect(digest(OverlayRef(base, custom))).To(Equal(want))
		Expect(digest(OverlayRef(base, other))).NotTo(Equal(want))
		Expect(digest(OverlayRef(other, custom))).NotTo(Equal(want))

		_, load, err := Resolve(context.Background(), OverlayRef(base, custom))
		Expect(err).NotTo(HaveOccurred())
		img, err := load()
		Expect(err).NotTo(HaveOccurred())
		var inputs int64
		for _, ref := range []string{base, custom} {
			_, l, err := Resolve(context.Background(), ref)
			Expect(err).NotTo(HaveOccurred())
			in, err := l()
			Expect(err).NotTo(HaveOccurred())
			inputs += layerBytes(in)
		}
		Expect(layerBytes(img)).To(Equal(inputs))

		_, _, err = Resolve(context.Background(), OverlayPrefix+base)
		Expect(err).To(HaveOccurred())
		_, _, err = Resolve(context.Background(), OverlayRef(base, "example.com/guest:latest"))
		Expect(err).To(HaveOccurred())
	})

	It("finds and forgets a cache entry without the registry", func() {
		hex := strings.Repeat("a", 64)
		ref := OverlayRef("unreachable.invalid/base@sha256:"+hex, "unreachable.invalid/custom@sha256:"+hex)
		cache := GinkgoT().TempDir()
		Expect(Cached(context.Background(), cache, ref)).To(BeFalse())
		digest, _, err := Resolve(context.Background(), ref)
		Expect(err).NotTo(HaveOccurred())
		entry := cache + "/" + Key(digest)
		Expect(os.MkdirAll(entry, 0o700)).To(Succeed())
		Expect(os.WriteFile(entry+"/env.json", []byte("[]"), 0o600)).To(Succeed())
		Expect(Cached(context.Background(), cache, ref)).To(BeTrue())
		Expect(Forget(context.Background(), cache, ref)).To(Succeed())
		Expect(Cached(context.Background(), cache, ref)).To(BeFalse())
	})

	DescribeTable("says that a refused image must be public",
		func(status int) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v2/" {
					return
				}
				w.WriteHeader(status)
			}))
			DeferCleanup(srv.Close)
			ref := strings.TrimPrefix(srv.URL, "http://") + "/private@sha256:" + strings.Repeat("a", 64)
			_, _, cache, err := prepareTree(OverlayRef(layoutOf(baseEntries()), ref))
			Expect(err).To(MatchError(ContainSubstring("the registry refused an anonymous pull; the image must be public")))
			assertNoCacheEntry(cache)
		},
		Entry("401", http.StatusUnauthorized),
		Entry("403", http.StatusForbidden),
	)
})
