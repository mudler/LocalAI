//go:build !windows

package main

import (
	"encoding/base64"
	"encoding/binary"
	"math"
	"strings"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"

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

	It("refuses a WAV whose rate would blow up the resampled buffer", func() {
		for _, rate := range []uint32{1, minSampleRate - 1, maxSampleRate + 1} {
			w := wav16(int(rate), 1, 0)
			w = w[:44]
			data := make([]byte, 2000)
			binary.LittleEndian.PutUint32(w[40:], uint32(len(data)))
			_, err := wavToFloat32(append(w, data...))
			Expect(err).To(MatchError(ContainSubstring("the rate must be")), "rate %d", rate)
		}
	})

	It("refuses a session config with a rate out of range and keeps the old rates", func() {
		d := &duplex{}
		Expect(d.configure(&pb.AudioToAudioConfig{})).To(Succeed())
		Expect(d.inRate).To(Equal(inputRate))
		Expect(d.outRate).To(Equal(outputRate))
		Expect(d.configure(&pb.AudioToAudioConfig{InputSampleRate: 1})).To(MatchError(ContainSubstring("each must be")))
		Expect(d.configure(&pb.AudioToAudioConfig{OutputSampleRate: maxSampleRate + 1})).To(MatchError(ContainSubstring("each must be")))
		Expect(d.inRate).To(Equal(inputRate))
		Expect(d.outRate).To(Equal(outputRate))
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
