//go:build !windows

package main

import (
	"encoding/base64"
	"encoding/binary"
	"math"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Tool markup", func() {
	It("writes the tools as Python's json.dumps does", func() {
		out, err := pythonJSON([]byte(`[{"b":1,"a":[true,null,"x<y"],"c":{"d":{}}},[]]`))
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(Equal(`[{"b": 1, "a": [true, null, "x<y"], "c": {"d": {}}}, []]`))
	})

	It("holds back markup split across deltas", func() {
		s := &toolSplitter{}
		var out strings.Builder
		for _, d := range []string{"Sure <", "fun", "ction name=\"f\"><param name=\"a\">1</param></function> tail"} {
			out.WriteString(s.write(d))
		}
		Expect(out.String()).To(Equal("Sure "))
		tools, err := parseTools(`[{"type":"function","function":{"name":"f"}}]`)
		Expect(err).ToNot(HaveOccurred())
		calls, rest := parseToolCalls(s.held(), tools)
		Expect(calls).To(HaveLen(1))
		Expect(calls[0].Arguments).To(MatchJSON(`{"a":"1"}`))
		Expect(rest).To(Equal("tail"))
	})

	It("lets text through that only looks like the start of markup", func() {
		s := &toolSplitter{}
		Expect(s.write("a < b and <f")).To(Equal("a < b and "))
		Expect(s.write("oo>")).To(Equal("<foo>"))
	})

	It("reads CDATA, typed and unknown calls", func() {
		tools, err := parseTools(weatherTools)
		Expect(err).ToNot(HaveOccurred())
		calls, rest := parseToolCalls(`<function name="get_weather"><param name="city"><![CDATA[a<b
c]]></param><param name="days">2</param></function><function name="nope"></function>`, tools)
		Expect(calls).To(HaveLen(1))
		Expect(calls[0].Arguments).To(MatchJSON(`{"city":"a<b\nc","days":2}`))
		Expect(rest).To(Equal(`<function name="nope"></function>`))
	})
})

var _ = Describe("Audio conversion", func() {
	It("decodes float WAV and resamples it", func() {
		n := 24000
		data := make([]byte, 4*n)
		for i := range n {
			binary.LittleEndian.PutUint32(data[4*i:], math.Float32bits(0.25))
		}
		w := wav16(24000, 1, 0)
		w = w[:44]
		binary.LittleEndian.PutUint16(w[20:], 3)
		binary.LittleEndian.PutUint16(w[34:], 32)
		binary.LittleEndian.PutUint32(w[40:], uint32(len(data)))
		f, err := wavToFloat32(append(w, data...))
		Expect(err).ToNot(HaveOccurred())
		Expect(f).To(HaveLen(16000))
		Expect(f[100]).To(BeNumerically("~", 0.25, 1e-6))
	})

	It("clips float samples into 16-bit PCM", func() {
		b := make([]byte, 12)
		binary.LittleEndian.PutUint32(b[0:], math.Float32bits(2))
		binary.LittleEndian.PutUint32(b[4:], math.Float32bits(-2))
		binary.LittleEndian.PutUint32(b[8:], math.Float32bits(float32(math.NaN())))
		pcm, err := float32Base64ToPCM16(base64.StdEncoding.EncodeToString(b))
		Expect(err).ToNot(HaveOccurred())
		Expect(int16(binary.LittleEndian.Uint16(pcm[0:]))).To(BeEquivalentTo(32767))
		Expect(int16(binary.LittleEndian.Uint16(pcm[2:]))).To(BeEquivalentTo(-32768))
		Expect(int16(binary.LittleEndian.Uint16(pcm[4:]))).To(BeEquivalentTo(0))
	})
})
