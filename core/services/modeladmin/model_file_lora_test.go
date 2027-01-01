package modeladmin_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/modeladmin"
)

// safetensorsFile builds a safetensors file with these tensor names.
func safetensorsFile(names ...string) []byte {
	header := map[string]any{"__metadata__": map[string]string{"format": "pt"}}
	for _, n := range names {
		header[n] = map[string]any{"dtype": "F32", "shape": []int{1}, "data_offsets": []int{0, 4}}
	}
	raw, err := json.Marshal(header)
	Expect(err).ToNot(HaveOccurred())
	out := binary.LittleEndian.AppendUint64(nil, uint64(len(raw)))
	return append(append(out, raw...), 0, 0, 0, 0)
}

type gguf struct{ bytes.Buffer }

func (g *gguf) u32(v uint32) { Expect(binary.Write(g, binary.LittleEndian, v)).To(Succeed()) }
func (g *gguf) u64(v uint64) { Expect(binary.Write(g, binary.LittleEndian, v)).To(Succeed()) }
func (g *gguf) str(s string) {
	g.u64(uint64(len(s)))
	g.WriteString(s)
}

// ggufFile builds a GGUF header: string metadata, one string array (as a
// tokenizer has) and these tensor names.
func ggufFile(meta [][2]string, names ...string) []byte {
	g := &gguf{}
	g.WriteString("GGUF")
	g.u32(3)
	g.u64(uint64(len(names)))
	g.u64(uint64(len(meta) + 2))
	for _, kv := range meta {
		g.str(kv[0])
		g.u32(8) // string
		g.str(kv[1])
	}
	g.str("adapter.lora.alpha")
	g.u32(6) // float32
	g.u32(0)
	g.str("tokenizer.ggml.tokens")
	g.u32(9) // array
	g.u32(8)
	g.u64(2)
	g.str("a")
	g.str("b")
	for _, n := range names {
		g.str(n)
		g.u32(2)
		g.u64(4)
		g.u64(4)
		g.u32(0)
		g.u64(0)
	}
	return g.Bytes()
}

var _ = Describe("LoRA detection in ListModelFiles", func() {
	var dir string

	classify := func(name string, content []byte) modeladmin.LoRAStatus {
		Expect(os.WriteFile(filepath.Join(dir, name), content, 0o600)).To(Succeed())
		res, err := modeladmin.ListModelFiles(context.Background(), dir, modeladmin.ModelFileListRequest{})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Files).To(HaveLen(1))
		return res.Files[0].LoRA
	}

	BeforeEach(func() { dir = GinkgoT().TempDir() })

	DescribeTable("reads the tensor names of a safetensors file, whatever the file is called",
		func(want modeladmin.LoRAStatus, names ...string) {
			Expect(classify("x.safetensors", safetensorsFile(names...))).To(Equal(want))
		},
		Entry("kohya", modeladmin.LoRAYes,
			"lora_unet_down_blocks_0_proj_in.lora_down.weight", "lora_unet_down_blocks_0_proj_in.lora_up.weight", "lora_unet_down_blocks_0_proj_in.alpha"),
		Entry("PEFT", modeladmin.LoRAYes,
			"base_model.model.layers.0.mlp.down_proj.lora_A.weight", "base_model.model.layers.0.mlp.down_proj.lora_B.weight"),
		Entry("PEFT with an adapter name", modeladmin.LoRAYes, "unet.to_q.lora_A.default.weight", "unet.to_q.lora_B.default.weight"),
		Entry("old diffusers", modeladmin.LoRAYes, "unet.attn1.processor.to_q_lora.down.weight", "unet.attn1.processor.to_q_lora.up.weight"),
		Entry("XLabs", modeladmin.LoRAYes, "double_blocks.0.processor.proj_lora1.down.weight", "double_blocks.0.processor.proj_lora1.up.weight"),
		Entry("LoHa", modeladmin.LoRAYes, "lora_unet_a.hada_w1_a", "lora_unet_a.hada_w1_b", "lora_unet_a.hada_w2_a", "lora_unet_a.hada_w2_b", "lora_unet_a.alpha"),
		Entry("LoKr", modeladmin.LoRAYes, "lycoris_a.lokr_w1", "lycoris_a.lokr_w2", "lycoris_a.alpha"),
		Entry("with difference tensors and DoRA scales", modeladmin.LoRAYes,
			"diffusion_model.blocks.0.k.lora_down.weight", "diffusion_model.blocks.0.k.lora_up.weight",
			"diffusion_model.blocks.0.k.diff_b", "diffusion_model.blocks.0.norm.diff", "diffusion_model.blocks.0.k.dora_scale"),
		Entry("a full model", modeladmin.LoRANo, "model.layers.0.mlp.down_proj.weight", "lm_head.weight"),
		Entry("a model with a norm called alpha", modeladmin.LoRANo, "decoder.snake.alpha", "decoder.conv.weight"),
		Entry("adapter tensors beside full weights", modeladmin.LoRAUnknown, "a.lora_A.weight", "a.lora_B.weight", "a.base_layer.weight"),
		Entry("another adapter kind", modeladmin.LoRAUnknown, "lora_unet_a.oft_blocks", "lora_unet_a.alpha"),
		Entry("only difference tensors", modeladmin.LoRAUnknown, "blocks.0.k.diff"),
		Entry("a LoRA name scheme nobody knows", modeladmin.LoRAUnknown, "a.lora_foo.weight"),
		Entry("no tensors", modeladmin.LoRAUnknown),
	)

	DescribeTable("reads the header of a GGUF file",
		func(want modeladmin.LoRAStatus, meta [][2]string, names ...string) {
			Expect(classify("x.gguf", ggufFile(meta, names...))).To(Equal(want))
		},
		Entry("llama.cpp adapter", modeladmin.LoRAYes, [][2]string{{"general.type", "adapter"}, {"adapter.type", "lora"}},
			"blk.0.ffn_down.weight.lora_a", "blk.0.ffn_down.weight.lora_b"),
		Entry("another adapter", modeladmin.LoRANo, [][2]string{{"general.type", "adapter"}, {"adapter.type", "cvec"}}, "direction.1"),
		Entry("llama.cpp model", modeladmin.LoRANo, [][2]string{{"general.type", "model"}}, "token_embd.weight"),
		Entry("no type, LoRA tensors", modeladmin.LoRAYes, nil, "lora_unet_a.lora_down.weight", "lora_unet_a.lora_up.weight"),
		Entry("no type, llama.cpp style tensors", modeladmin.LoRAYes, nil, "a.weight.lora_a", "a.weight.lora_b"),
		Entry("no type, model tensors", modeladmin.LoRANo, nil, "model.diffusion_model.a.weight"),
	)

	DescribeTable("answers unknown for a file it cannot read",
		func(name string, content []byte) {
			Expect(classify(name, content)).To(Equal(modeladmin.LoRAUnknown))
		},
		Entry("a pickle", "x.pt", []byte("\x80\x02}q\x00.")),
		Entry("a checkpoint", "x.ckpt", []byte("PK")),
		Entry("empty safetensors", "x.safetensors", []byte{}),
		Entry("a header length past the end", "x.safetensors", binary.LittleEndian.AppendUint64(nil, 1<<20)),
		Entry("a huge header length", "x.safetensors", binary.LittleEndian.AppendUint64(nil, ^uint64(0))),
		Entry("a header that is not JSON", "x.safetensors", append(binary.LittleEndian.AppendUint64(nil, 3), "abc"...)),
		Entry("not GGUF", "x.gguf", []byte("nonsense nonsense nonsense")),
		Entry("truncated GGUF", "x.gguf", []byte("GGUF\x03\x00\x00\x00")),
		Entry("GGUF with huge counts", "x.gguf", append([]byte("GGUF\x03\x00\x00\x00"), bytes.Repeat([]byte{0xff}, 64)...)),
		Entry("GGUF with a huge string", "x.gguf", append([]byte("GGUF\x03\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00"), bytes.Repeat([]byte{0x7f}, 8)...)),
	)

	It("says no for a file that holds no weights", func() {
		Expect(classify("m.yaml", []byte("name: m"))).To(Equal(modeladmin.LoRANo))
	})
})

var _ = Describe("ListModelFiles filters", func() {
	var dir string

	write := func(rel string, content []byte) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		Expect(os.MkdirAll(filepath.Dir(p), 0o750)).To(Succeed())
		Expect(os.WriteFile(p, content, 0o600)).To(Succeed())
	}
	list := func(req modeladmin.ModelFileListRequest) (*modeladmin.ModelFileList, []string) {
		res, err := modeladmin.ListModelFiles(context.Background(), dir, req)
		Expect(err).ToNot(HaveOccurred())
		paths := []string{}
		for _, f := range res.Files {
			paths = append(paths, f.Path)
		}
		return res, paths
	}

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		lora := safetensorsFile("a.lora_down.weight", "a.lora_up.weight")
		for _, n := range []string{"a1.txt", "a2.txt", "a3.txt"} {
			write(n, nil)
		}
		write("b/model.safetensors", safetensorsFile("a.weight"))
		write("c/Watercolor.safetensors", lora)
		write("d/e/f/ink.SAFETENSORS", lora)
		write("z/old.pt", nil)
	})

	It("filters before the limit, so a late match is found", func() {
		res, paths := list(modeladmin.ModelFileListRequest{LoRA: modeladmin.LoRAYes, Limit: 2})
		Expect(paths).To(Equal([]string{"c/Watercolor.safetensors", "d/e/f/ink.SAFETENSORS"}))
		Expect(res.Truncated).To(BeFalse())

		_, paths = list(modeladmin.ModelFileListRequest{Name: "water", Limit: 1})
		Expect(paths).To(Equal([]string{"c/Watercolor.safetensors"}))
	})

	It("filters by extension, with or without the dot, in any case", func() {
		for _, ext := range []string{"safetensors", ".SafeTensors"} {
			_, paths := list(modeladmin.ModelFileListRequest{Extension: ext})
			Expect(paths).To(HaveLen(3), ext)
		}
	})

	It("matches the name filter on the file name, not on its folders", func() {
		// "b" is a folder; no file name holds it.
		_, paths := list(modeladmin.ModelFileListRequest{Name: "b"})
		Expect(paths).To(BeEmpty())
	})

	It("filters by LoRA status", func() {
		_, paths := list(modeladmin.ModelFileListRequest{LoRA: modeladmin.LoRAUnknown})
		Expect(paths).To(Equal([]string{"z/old.pt"}))
		_, paths = list(modeladmin.ModelFileListRequest{LoRA: modeladmin.LoRANo, Extension: "safetensors"})
		Expect(paths).To(Equal([]string{"b/model.safetensors"}))
	})

	It("pages with offset until nothing is left", func() {
		var all []string
		offset, pages := 0, 0
		for {
			res, paths := list(modeladmin.ModelFileListRequest{Offset: offset, Limit: 3})
			all = append(all, paths...)
			pages++
			if !res.Truncated {
				Expect(res.NextOffset).To(BeZero())
				break
			}
			Expect(res.NextOffset).To(Equal(offset + 3))
			offset = res.NextOffset
		}
		Expect(pages).To(Equal(3))
		_, whole := list(modeladmin.ModelFileListRequest{})
		Expect(all).To(Equal(whole))
		Expect(all).To(HaveLen(7))
	})

	DescribeTable("refuses a bad filter",
		func(req modeladmin.ModelFileListRequest, want string) {
			_, err := modeladmin.ListModelFiles(context.Background(), dir, req)
			Expect(err).To(MatchError(modeladmin.ErrModelFileInvalid))
			Expect(err.Error()).To(ContainSubstring(want))
		},
		Entry("negative offset", modeladmin.ModelFileListRequest{Offset: -1}, "offset"),
		Entry("unknown LoRA value", modeladmin.ModelFileListRequest{LoRA: "maybe"}, "lora"),
	)
})
