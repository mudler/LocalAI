package utils

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

const (
	// normalizedBytesPerSecond is the rate of the 16 kHz mono s16 PCM that
	// NormalizeAudioBase64 produces.
	normalizedBytesPerSecond = 16000 * 2

	// MaxTranscodedAudioBytes bounds the PCM that one request can expand to:
	// 10 minutes. A compressed upload of a few hundred kilobytes can otherwise
	// become hundreds of megabytes in memory.
	MaxTranscodedAudioBytes int64 = 10 * 60 * normalizedBytesPerSecond
)

// ErrAudioTooLong is returned when audio decodes to more PCM than allowed.
var ErrAudioTooLong = errors.New("audio is too long")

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

// transcodableDemuxer names the ffmpeg demuxer for the containers LocalAI
// transcodes, or "" for anything else. The input is untrusted, so ffmpeg is
// never left to guess: some of its demuxers (playlists, concat scripts) open
// other files or URLs.
func transcodableDemuxer(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("OggS")):
		return "ogg"
	case bytes.HasPrefix(data, []byte{0x1A, 0x45, 0xDF, 0xA3}): // EBML: WebM, Matroska
		return "matroska"
	case len(data) >= 8 && bytes.Equal(data[4:8], []byte("ftyp")): // MP4, M4A
		return "mov"
	case len(data) >= 2 && data[0] == 0xFF && data[1]&0xF6 == 0xF0: // AAC ADTS
		return "aac"
	}
	return ""
}

// NormalizeAudioBase64 transcodes Ogg, WebM, MP4 and AAC audio to 16 kHz mono
// WAV with ffmpeg, because llama.cpp cannot decode them (browsers record
// Ogg/WebM Opus). Any other input is returned unchanged.
//
// pcmBytes is the size of the PCM it produced, 0 when b64 is returned as is.
// Audio that decodes to more than maxPCMBytes fails with ErrAudioTooLong.
func NormalizeAudioBase64(ctx context.Context, b64 string, maxPCMBytes int64) (out string, pcmBytes int64, err error) {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", 0, fmt.Errorf("decode audio base64: %w", err)
	}
	// NormalizeBase64 can put an empty tag in front, which hides the format.
	data = bytes.TrimPrefix(data, emptyID3Tag)
	demuxer := transcodableDemuxer(data)
	if isMiniaudioFormat(data) || demuxer == "" {
		return b64, 0, nil
	}

	dir, err := os.MkdirTemp("", "localai-audio-")
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	src := filepath.Join(dir, "in")
	dst := filepath.Join(dir, "out.wav")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		return "", 0, err
	}

	// ffmpeg stops one second past the limit: enough to tell that the input is
	// too long without decoding the rest of it.
	seconds := maxPCMBytes/normalizedBytesPerSecond + 1
	ffmpegOut, err := ffmpegCommandContext(ctx, []string{
		"-nostdin",
		"-protocol_whitelist", "file", "-f", demuxer, "-i", src,
		"-vn", "-t", strconv.FormatInt(seconds, 10),
		"-ar", "16000", "-ac", "1", "-acodec", "pcm_s16le", "-f", "wav", dst,
	})
	if err != nil {
		return "", 0, fmt.Errorf("transcode audio: %w out: %s", err, ffmpegOut)
	}
	pcmBytes = wavAudioBytes(dst)
	if pcmBytes <= 0 {
		return "", 0, fmt.Errorf("transcode audio: ffmpeg produced no audio out: %s", ffmpegOut)
	}
	if pcmBytes > maxPCMBytes {
		return "", 0, ErrAudioTooLong
	}
	wavData, err := os.ReadFile(dst)
	if err != nil {
		return "", 0, err
	}
	return base64.StdEncoding.EncodeToString(wavData), pcmBytes, nil
}
