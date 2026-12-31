package main

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
)

const (
	// inputRate is the rate of the speech encoder; the server reads audio
	// as 16 kHz mono float32 PCM.
	inputRate = 16000
	// outputRate is the rate of the speech decoder (Token2Wav); the server
	// sends audio as 24 kHz mono float32 PCM and says so only on the FC path.
	outputRate = 24000

	// minSampleRate and maxSampleRate bound the rates the backend accepts
	// from a WAV header or a session config. Resampling scales the buffer by
	// the ratio of the rates, so a header that claims a rate of a few Hz
	// would make a small input grow to gigabytes.
	minSampleRate = 4000
	maxSampleRate = 192000
)

// validSampleRate reports whether rate is in the range the backend resamples.
func validSampleRate(rate int) bool {
	return rate >= minSampleRate && rate <= maxSampleRate
}

// stripDataURL drops a "data:...;base64," prefix.
func stripDataURL(s string) string {
	if strings.HasPrefix(s, "data:") {
		if i := strings.Index(s, ","); i >= 0 {
			return s[i+1:]
		}
	}
	return s
}

// wavToFloat32 decodes a WAV file to mono float32 samples at inputRate.
// LocalAI's request middleware turns compressed audio into WAV, and passes
// WAV, MP3 and FLAC through; the server takes only raw PCM, so the backend
// decodes 8/16/24/32-bit integer and 32-bit float WAV and refuses the rest.
func wavToFloat32(data []byte) ([]float32, error) {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, errors.New("audio is not a WAV file; send WAV (16 kHz mono is best)")
	}
	var (
		format, channels, bits int
		rate                   int
		pcm                    []byte
		haveFmt                bool
	)
	for off := 12; off+8 <= len(data); {
		id := string(data[off : off+4])
		size := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		body := off + 8
		if size < 0 || body+size > len(data) {
			size = len(data) - body
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return nil, errors.New("WAV fmt chunk is too short")
			}
			format = int(binary.LittleEndian.Uint16(data[body:]))
			channels = int(binary.LittleEndian.Uint16(data[body+2:]))
			rate = int(binary.LittleEndian.Uint32(data[body+4:]))
			bits = int(binary.LittleEndian.Uint16(data[body+14:]))
			if format == 0xFFFE && size >= 26 { // WAVE_FORMAT_EXTENSIBLE: the sub-format
				format = int(binary.LittleEndian.Uint16(data[body+24:]))
			}
			haveFmt = true
		case "data":
			pcm = data[body : body+size]
		}
		off = body + size + (size & 1)
	}
	if !haveFmt || pcm == nil {
		return nil, errors.New("WAV has no fmt or data chunk")
	}
	if channels <= 0 || !validSampleRate(rate) {
		return nil, fmt.Errorf("WAV has %d channels at %d Hz; the rate must be %d to %d Hz", channels, rate, minSampleRate, maxSampleRate)
	}
	var sample func(b []byte) float32
	switch {
	case format == 1 && bits == 8:
		sample = func(b []byte) float32 { return (float32(b[0]) - 128) / 128 }
	case format == 1 && bits == 16:
		sample = func(b []byte) float32 { return float32(int16(binary.LittleEndian.Uint16(b))) / 32768 }
	case format == 1 && bits == 24:
		sample = func(b []byte) float32 {
			v := int32(b[0]) | int32(b[1])<<8 | int32(int8(b[2]))<<16
			return float32(v) / 8388608
		}
	case format == 1 && bits == 32:
		sample = func(b []byte) float32 { return float32(int32(binary.LittleEndian.Uint32(b))) / 2147483648 }
	case format == 3 && bits == 32:
		sample = func(b []byte) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b)) }
	default:
		return nil, fmt.Errorf("WAV format %d with %d bits is not supported", format, bits)
	}
	width := bits / 8
	frame := width * channels
	n := len(pcm) / frame
	mono := make([]float32, n)
	for i := range n {
		var sum float32
		for ch := range channels {
			sum += sample(pcm[i*frame+ch*width:])
		}
		mono[i] = sum / float32(channels)
	}
	return resampleFloat32(mono, rate, inputRate), nil
}

// resampleFloat32 resamples by linear interpolation. Speech input to an
// encoder does not need more than that.
func resampleFloat32(in []float32, from, to int) []float32 {
	if from == to || len(in) == 0 {
		return in
	}
	ratio := float64(from) / float64(to)
	n := int(float64(len(in)) / ratio)
	out := make([]float32, n)
	for i := range n {
		pos := float64(i) * ratio
		j := int(pos)
		frac := float32(pos - float64(j))
		k := min(j+1, len(in)-1)
		out[i] = in[j]*(1-frac) + in[k]*frac
	}
	return out
}

// float32Base64 encodes samples as the server reads them: little-endian
// float32, base64.
func float32Base64(samples []float32) string {
	b := make([]byte, 4*len(samples))
	for i, s := range samples {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(s))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// pcm16ToFloat32 converts signed 16-bit little-endian PCM.
func pcm16ToFloat32(pcm []byte) []float32 {
	out := make([]float32, len(pcm)/2)
	for i := range out {
		out[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
	}
	return out
}

// float32Base64ToPCM16 decodes the server's base64 float32 PCM into the
// signed 16-bit little-endian PCM LocalAI carries in Reply.audio and in
// response.audio.delta. The rate is unchanged (no resampling).
func float32Base64ToPCM16(b64 string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("audio delta is not base64: %w", err)
	}
	n := len(raw) / 4
	out := make([]byte, 2*n)
	for i := range n {
		f := math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
		if f != f { // NaN
			f = 0
		}
		v := math.Round(float64(f) * 32767)
		v = math.Max(-32768, math.Min(32767, v))
		binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(v)))
	}
	return out, nil
}

// rms16 is the RMS of signed 16-bit little-endian PCM.
func rms16(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return 0
	}
	var sum float64
	for i := range n {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[2*i:])))
		sum += v * v
	}
	return math.Sqrt(sum / float64(n))
}

// resamplePCM16 resamples signed 16-bit little-endian PCM.
func resamplePCM16(pcm []byte, from, to int) []byte {
	if from == to || from <= 0 || to <= 0 {
		return pcm
	}
	f := resampleFloat32(pcm16ToFloat32(pcm), from, to)
	out := make([]byte, 2*len(f))
	for i, s := range f {
		v := math.Max(-32768, math.Min(32767, math.Round(float64(s)*32768)))
		binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(v)))
	}
	return out
}
