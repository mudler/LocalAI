package utils

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/go-audio/wav"
)

// ReadMono16kFloat32 converts path to 16 kHz mono PCM and returns the samples
// as float32 in [-1, 1], the range VAD backends already take in VADRequest.audio.
//
// A WAV that is already 16 kHz mono 16-bit is copied through. Anything else is
// transcoded with ffmpeg. The Go VAD backends share this so a file upload
// becomes the same buffer a JSON sample array already is.
func ReadMono16kFloat32(path string) ([]float32, error) {
	dir, err := os.MkdirTemp("", "vad-pcm")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	converted := filepath.Join(dir, "converted.wav")
	if err := AudioToWav(path, converted); err != nil {
		return nil, fmt.Errorf("read audio: %w", err)
	}

	// #nosec G304 -- converted is filepath.Join of a directory this function
	// just created and a constant name. The caller path is only the input to
	// AudioToWav and never reaches this open.
	fh, err := os.Open(converted)
	if err != nil {
		return nil, err
	}
	defer func() { _ = fh.Close() }()

	buf, err := wav.NewDecoder(fh).FullPCMBuffer()
	if err != nil {
		return nil, fmt.Errorf("read audio: %w", err)
	}
	if buf == nil {
		return nil, fmt.Errorf("read audio: empty wav")
	}
	return buf.AsFloat32Buffer().Data, nil
}

// SamplesFromRequest is the PCM a VAD backend runs on. A path is decoded to
// 16 kHz mono. With no path, the sample array is returned unchanged.
func SamplesFromRequest(dst string, audio []float32) ([]float32, error) {
	if dst != "" {
		return ReadMono16kFloat32(dst)
	}
	return audio, nil
}
