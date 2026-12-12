package localaitools

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/studio/wellknown"
)

// loadedChooser picks as the real choosers do: a loaded model first.
type loadedChooser struct {
	names  []string
	loaded map[string]bool
}

func (c loadedChooser) FirstModel(context.Context, config.ModelConfigUsecase) (string, error) {
	return FirstPreferLoaded(c.names, c.loaded), nil
}

var _ = Describe("preferring a loaded model", func() {
	names := []string{"zeta", "alpha", "mid"}

	It("takes a loaded model before the first by name", func() {
		Expect(FirstPreferLoaded(names, map[string]bool{"zeta": true})).To(Equal("zeta"))
	})

	It("takes the first loaded by name when several are loaded", func() {
		Expect(FirstPreferLoaded(names, map[string]bool{"zeta": true, "mid": true})).To(Equal("mid"))
	})

	It("keeps the order by name when none is loaded or the state is unreadable", func() {
		Expect(FirstPreferLoaded(names, nil)).To(Equal("alpha"))
		Expect(FirstPreferLoaded(names, map[string]bool{})).To(Equal("alpha"))
		Expect(FirstPreferLoaded(names, map[string]bool{"other": true})).To(Equal("alpha"))
	})

	It("returns nothing for no names, and does not reorder the caller's slice", func() {
		Expect(FirstPreferLoaded(nil, map[string]bool{"x": true})).To(BeEmpty())
		in := []string{"b", "a"}
		_ = FirstPreferLoaded(in, nil)
		Expect(in).To(Equal([]string{"b", "a"}))
	})

	Describe("the model of a client tool", func() {
		spec := clientSpec(ToolGenerateImage)

		It("is a loaded model when nothing names one and there is no default", func() {
			i := &Inference{Models: loadedChooser{names: names, loaded: map[string]bool{"zeta": true}}}
			p, err := i.choose(context.Background(), "", spec)
			Expect(err).ToNot(HaveOccurred())
			Expect(p.Model).To(Equal("zeta"))
		})

		It("is the first by name when the loaded state cannot be read", func() {
			i := &Inference{Models: loadedChooser{names: names}}
			p, err := i.choose(context.Background(), "", spec)
			Expect(err).ToNot(HaveOccurred())
			Expect(p.Model).To(Equal("alpha"))
		})

		It("is the user's default, even when another model is loaded", func() {
			i := &Inference{
				Models: loadedChooser{names: names, loaded: map[string]bool{"zeta": true}},
				Defaults: func(context.Context, string) wellknown.Default {
					return wellknown.Default{Kind: wellknown.DefaultModel, Model: "mid"}
				},
			}
			p, err := i.choose(context.Background(), "", spec)
			Expect(err).ToNot(HaveOccurred())
			Expect(p.Model).To(Equal("mid"))
		})

		It("still stops on an ask default, even when a model is loaded", func() {
			i := &Inference{
				Models: loadedChooser{names: names, loaded: map[string]bool{"zeta": true}},
				Defaults: func(context.Context, string) wellknown.Default {
					return wellknown.Default{Kind: wellknown.DefaultAsk}
				},
			}
			_, err := i.choose(context.Background(), "", spec)
			Expect(err).To(BeAssignableToTypeOf(&AskModelError{}))
		})

		It("is the model the caller names, even when another is loaded", func() {
			i := &Inference{Models: loadedChooser{names: names, loaded: map[string]bool{"zeta": true}}}
			p, err := i.choose(context.Background(), "alpha", spec)
			Expect(err).ToNot(HaveOccurred())
			Expect(p.Model).To(Equal("alpha"))
		})
	})

	Describe("list_models", func() {
		list := func(rows []map[string]any) *ModelList {
			i := &Inference{Do: func(req *http.Request) (*http.Response, error) {
				b, _ := json.Marshal(map[string]any{"data": rows})
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
					Body: stringBody(string(b)), Request: req}, nil
			}}
			out, err := i.ListModels(context.Background(), ListModelsRequest{})
			Expect(err).ToNot(HaveOccurred())
			return out
		}

		It("marks loaded models and lists them first, by name within each group", func() {
			out := list([]map[string]any{
				{"id": "alpha", "capabilities": []string{"chat"}},
				{"id": "zeta", "capabilities": []string{"chat"}, "loaded": true},
				{"id": "beta", "capabilities": []string{"chat"}},
				{"id": "mid", "capabilities": []string{"chat"}, "loaded": true},
			})
			var got []string
			for _, m := range out.Models {
				got = append(got, m.Name)
			}
			Expect(got).To(Equal([]string{"mid", "zeta", "alpha", "beta"}))
			Expect(out.Models[0].Loaded).To(BeTrue())
			Expect(out.Models[2].Loaded).To(BeFalse())
		})

		It("keeps the order by name when the server sends no loaded flag", func() {
			out := list([]map[string]any{{"id": "b"}, {"id": "a"}})
			Expect(out.Models[0].Name).To(Equal("a"))
			Expect(out.Models[0].Loaded).To(BeFalse())
		})
	})

	It("points the model argument of every client tool at the loaded models", func() {
		schema, err := jsonschema.For[GenerateImageToolInput](nil)
		Expect(err).ToNot(HaveOccurred())
		raw, err := json.Marshal(schema)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring("Prefer one loaded (list_models)"))
	})
})

type bodyString struct{ *strings.Reader }

func (bodyString) Close() error { return nil }

func stringBody(s string) bodyString { return bodyString{strings.NewReader(s)} }
