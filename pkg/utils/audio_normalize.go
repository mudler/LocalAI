package utils

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
)

// isMiniaudioFormat reports whether data starts with a WAV, FLAC or MP3
// signature, the only containers llama.cpp's mtmd decoder (miniaudio) reads.
func isMiniaudioFormat(data []byte) bool {
	switch {
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE")):
		return true
	case bytes.HasPrefix(data, []byte("fLaC")), bytes.HasPrefix(data, []byte("ID3")):
		return true
	case len(data) >= 2 && data[0] == 0xFF && data[1]&0xE0 == 0xE0 && data[1]&0x06 != 0:
		// MPEG frame sync with a real layer (layer bits 00 are AAC ADTS)
		return true
	}
	return false
}

// NormalizeAudioBase64 returns b64 unchanged if it is WAV, MP3 or FLAC, and
// otherwise transcodes it to WAV with ffmpeg. Browsers record Ogg/WebM Opus,
// which llama.cpp cannot decode.
func NormalizeAudioBase64(b64 string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", fmt.Errorf("decode audio base64: %w", err)
	}
	if isMiniaudioFormat(data) {
		return b64, nil
	}

	dir, err := os.MkdirTemp("", "localai-audio-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)

	src := filepath.Join(dir, "in")
	dst := filepath.Join(dir, "out.wav")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		return "", err
	}
	if err := AudioToWav(src, dst); err != nil {
		return "", err
	}
	out, err := os.ReadFile(dst)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(out), nil
}
