package modelupdates_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/modelupdates"
)

var _ = Describe("A model upgrade with a file two models share", func() {
	var (
		f   *fixture
		ctx context.Context
	)

	const projector = "mmproj-shared.gguf"

	// hosted publishes content under dir in the source tree and names it
	// filename, so the same bytes can move to another address.
	hosted := func(dir, filename, content string) gallery.File {
		path := filepath.Join(f.src, dir, filename)
		Expect(os.MkdirAll(filepath.Dir(path), 0750)).To(Succeed())
		Expect(os.WriteFile(path, []byte(content), 0600)).To(Succeed())
		return gallery.File{Filename: filename, URI: "file://" + path, SHA256: gallery.SHA256Hex([]byte(content))}
	}
	entry := func(name string, weights, mmproj gallery.File) gallery.GalleryModel {
		return gallery.GalleryModel{
			Metadata:  gallery.Metadata{Name: name, AdditionalFiles: []gallery.File{weights, mmproj}},
			Overrides: map[string]any{"backend": "llama-cpp", "mmproj": mmproj.Filename, "parameters": map[string]any{"model": weights.Filename}},
		}
	}
	// publish lists both models with their files under dir.
	publish := func(dir, mmprojName, mmprojContent string) {
		var entries []gallery.GalleryModel
		for _, name := range []string{"one", "two"} {
			entries = append(entries, entry(name,
				hosted(dir+"/"+name, name+".gguf", name+" weights"),
				hosted(dir+"/"+name, mmprojName, mmprojContent)))
		}
		f.publish(entries...)
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(f.dir, name))
		Expect(err).ToNot(HaveOccurred())
		return string(data)
	}
	upgrade := func(name string) error {
		u := &modelupdates.Upgrader{SystemState: f.systemState, ListGallery: f.list, Runtime: newRuntime(name), Instance: "a"}
		return u.Upgrade(ctx, modelupdates.Request{Name: name})
	}
	state := func(name string) any {
		svc := f.service(modelupdates.Options{})
		return itemOf(svc.CheckNow(ctx), name).State
	}

	BeforeEach(func() {
		f = newFixture()
		ctx = context.Background()
		publish("old", projector, "projector v1")
		f.install("one")
		f.install("two")
	})

	It("upgrades both when the files only moved to another address", func() {
		publish("new", projector, "projector v1")
		// The new address serves nothing: the upgrade must not download.
		Expect(os.RemoveAll(filepath.Join(f.src, "new"))).To(Succeed())

		svc := f.service(modelupdates.Options{})
		Expect(itemOf(svc.CheckNow(ctx), "one").ChangedFiles).To(BeEmpty())
		for _, name := range []string{"one", "two"} {
			Expect(upgrade(name)).To(Succeed())
			Expect(state(name)).To(Equal(modelupdates.StateUpToDate))
			sc, err := gallery.ReadSidecar(f.dir, name)
			Expect(err).ToNot(HaveOccurred())
			Expect(sc.Upgrade.RetainedFiles).To(BeEmpty())
			for _, m := range sc.Managed {
				Expect(m.URI).To(ContainSubstring("/new/"))
			}
		}
		Expect(read(projector)).To(Equal("projector v1"))
	})

	It("upgrades both when the new version gives the changed file a new name", func() {
		publish("new", "mmproj-shared-v2.gguf", "projector v2")

		Expect(upgrade("one")).To(Succeed())
		// The other model still needs the old file.
		Expect(read(projector)).To(Equal("projector v1"))
		Expect(read("mmproj-shared-v2.gguf")).To(Equal("projector v2"))

		Expect(upgrade("two")).To(Succeed())
		Expect(state("two")).To(Equal(modelupdates.StateUpToDate))
		sc, err := gallery.ReadSidecar(f.dir, "two")
		Expect(err).ToNot(HaveOccurred())
		Expect(sc.Upgrade.RetainedFiles).To(HaveLen(1))
		Expect(read(sc.Upgrade.RetainedFiles[0])).To(Equal("projector v1"))
	})

	It("refuses to change the bytes of the file under the same name", func() {
		publish("new", projector, "projector v2")

		for _, name := range []string{"one", "two"} {
			var refused *modelupdates.ErrRefused
			Expect(errors.As(upgrade(name), &refused)).To(BeTrue())
			Expect(refused.Reason).To(ContainSubstring(projector))
		}
		Expect(read(projector)).To(Equal("projector v1"))
	})

	It("is also repaired by installing the model again", func() {
		publish("new", projector, "projector v1")
		// The files on disk match, so the install must not download either.
		Expect(os.RemoveAll(filepath.Join(f.src, "new"))).To(Succeed())
		f.install("one")
		Expect(state("one")).To(Equal(modelupdates.StateUpToDate))
		Expect(read(projector)).To(Equal("projector v1"))
	})
})
