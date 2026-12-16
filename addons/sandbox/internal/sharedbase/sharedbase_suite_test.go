// SPDX-License-Identifier: MIT

package sharedbase_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/sandbox/sbtest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

func TestSharedBase(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Shared base Suite")
}

var bg = context.Background

// proj is a store with /proj and a writable view of it at proj.
type proj struct {
	st sbtest.KeyedStore
	v  workspace.View
}

func newProj(files ...string) proj {
	st := sbtest.OpenStore()
	_, err := st.Mkdir(bg(), sbtest.Admin, "/proj")
	Expect(err).ToNot(HaveOccurred())
	v, err := st.View(bg(), sbtest.Admin, []workspace.MountRequest{{Path: "/proj", At: "proj", Mode: workspace.ModeWrite}})
	Expect(err).ToNot(HaveOccurred())
	p := proj{st: sbtest.Keyed(st), v: v}
	for _, f := range files {
		p.put(f, "content of "+f)
	}
	return p
}

// put writes a file below /proj, with its folders.
func (p proj) put(rel, content string) {
	dir := "/proj"
	parts := strings.Split(rel, "/")
	for _, part := range parts[:len(parts)-1] {
		dir += "/" + part
		if _, err := p.st.Stat(bg(), sbtest.Admin, dir); err != nil {
			_, err = p.st.Mkdir(bg(), sbtest.Admin, dir)
			Expect(err).ToNot(HaveOccurred())
		}
	}
	_, err := p.st.Put(bg(), sbtest.Admin, "/proj/"+rel, strings.NewReader(content), workspace.PutOptions{Overwrite: true})
	Expect(err).ToNot(HaveOccurred())
}

func (p proj) rm(rel string) {
	Expect(p.st.Delete(bg(), sbtest.Admin, "/proj/"+rel)).To(Succeed())
}

func (p proj) mv(from, to string) {
	_, err := p.st.Move(bg(), sbtest.Admin, "/proj/"+from, "/proj/"+to)
	Expect(err).ToNot(HaveOccurred())
}

func (p proj) materialize() (string, int64) {
	dir := filepath.Join(GinkgoT().TempDir(), "tree")
	rev, err := p.st.Materialize(bg(), p.v, dir)
	Expect(err).ToNot(HaveOccurred())
	return dir, rev
}

// listing is every entry below dir: "d" for a folder, the content of a file,
// "-> target" for a link.
func listing(dir string) map[string]string {
	out := map[string]string{}
	Expect(filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = describe(p, e)
		return nil
	})).To(Succeed())
	return out
}

func describe(p string, e fs.DirEntry) string {
	switch {
	case e.IsDir():
		return "d"
	case e.Type()&fs.ModeSymlink != 0:
		t, err := os.Readlink(p)
		Expect(err).ToNot(HaveOccurred())
		return "-> " + t
	case e.Type()&fs.ModeCharDevice != 0:
		return "whiteout"
	}
	b, err := os.ReadFile(p)
	Expect(err).ToNot(HaveOccurred())
	return "f " + string(b)
}
