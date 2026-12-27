package utils

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/pkg/httpclient"
)

var base64DownloadClient = httpclient.NewWithTimeout(30*time.Second, httpclient.WithFollowRedirects(), httpclient.WithExternalOnly())

// Match `data:<mime>[;param=value...];base64,` — browser-produced data URIs
// often carry codec/charset params between the mime type and `;base64,`
// (e.g. MediaRecorder's `data:audio/webm;codecs=opus;base64,...`). The old
// `([^;]+)` form only tolerated exactly one segment, so anything with
// extra params failed the strip and tripped the downstream base64 decoder
// on the `data:` literal.
var dataURIPattern = regexp.MustCompile(`^data:[^,]+?;base64,`)

// ErrInvalidBase64 marks inline media that is not usable base64. It is a client
// error.
var ErrInvalidBase64 = errors.New("invalid base64 data")

// maxPathLength is PATH_MAX on Linux, the longest of the supported systems.
const maxPathLength = 4096

// jpegBase64Prefix is how the base64 of every JPEG starts.
const jpegBase64Prefix = "/9j/"

// emptyID3Tag is an ID3v2.3 tag with two bytes of padding. Its length is a
// multiple of three, so its base64 can go before other base64. Audio decoders
// skip such a tag.
var emptyID3Tag = []byte("ID3\x03\x00\x00\x00\x00\x00\x02\x00\x00")

// GetContentURIAsBase64 returns the content of an http(s) URL or of a base64
// data URI as standard padded base64. The payload of a data URI is decoded to
// check it: the result goes to backends that also accept a file path in the
// same field, so nothing else may pass through.
func GetContentURIAsBase64(s string) (string, error) {
	if strings.HasPrefix(s, "http") || strings.HasPrefix(s, "https") {
		if err := ValidateExternalURL(s); err != nil {
			return "", fmt.Errorf("URL validation failed: %w", err)
		}

		// download the image
		resp, err := base64DownloadClient.Get(s)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()

		// read the image data into memory
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", err
		}

		// encode the image data in base64
		return notPathLike(base64.StdEncoding.EncodeToString(data))
	}

	// Match any data URI prefix pattern
	if match := dataURIPattern.FindString(s); match != "" {
		xlog.Debug("Found data URI prefix", "prefix", match)
		return NormalizeBase64(s[len(match):])
	}

	return "", fmt.Errorf("not valid base64 data type string")
}

// NormalizeInlineBase64 is NormalizeBase64 for a field that holds base64 with
// or without a data URI prefix.
func NormalizeInlineBase64(s string) (string, error) {
	return NormalizeBase64(s[len(dataURIPattern.FindString(s)):])
}

// NormalizeBase64 decodes s to check it and returns it as standard padded
// base64. It accepts what clients send in practice: missing padding, white
// space and line breaks, the URL-safe alphabet and percent-encoding. A raw MP3
// or AAC stream gets an empty ID3 tag, see notPathLike.
func NormalizeBase64(s string) (string, error) {
	if s == "" {
		return "", fmt.Errorf("%w: it is empty", ErrInvalidBase64)
	}
	// The usual case needs no copy. The decoder skips line breaks, so those
	// take the other branch.
	if !strings.ContainsAny(s, "\r\n") {
		if _, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(s))); err == nil {
			return notPathLike(s)
		}
	}

	if strings.Contains(s, "%") {
		unescaped, err := url.PathUnescape(s)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrInvalidBase64, err)
		}
		s = unescaped
	}
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		case '-':
			return '+'
		case '_':
			return '/'
		}
		return r
	}, s)
	data, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidBase64, err)
	}
	if len(data) == 0 {
		return "", fmt.Errorf("%w: it is empty", ErrInvalidBase64)
	}
	return notPathLike(base64.StdEncoding.EncodeToString(data))
}

// notPathLike returns valid base64 in a form that does not read as an absolute
// path. The slash is part of the alphabet, so a short text can be both. The
// base64 of JPEG and of a raw MP3 or AAC (ADTS) stream starts with a slash too.
// JPEG has a fixed prefix and passes. The start of an audio stream varies and
// can look like a path, so an empty ID3 tag goes in front. A longer text cannot
// be a path, and any other short one is refused.
func notPathLike(encoded string) (string, error) {
	switch {
	case !strings.HasPrefix(encoded, "/"), strings.HasPrefix(encoded, jpegBase64Prefix):
		return encoded, nil
	case isRawAudioBase64(encoded):
		return base64.StdEncoding.EncodeToString(emptyID3Tag) + encoded, nil
	case len(encoded) >= maxPathLength:
		return encoded, nil
	}
	return "", fmt.Errorf("%w: it is not a known media format", ErrInvalidBase64)
}

// isRawAudioBase64 reports whether the data starts with the header of an MPEG
// layer III (MP3) or an ADTS (AAC) frame.
func isRawAudioBase64(encoded string) bool {
	if len(encoded) < 4 {
		return false
	}
	h, err := base64.StdEncoding.DecodeString(encoded[:4])
	if err != nil || len(h) != 3 || h[0] != 0xff {
		return false
	}
	mp3 := h[1]&0xe6 == 0xe2 && h[1]&0x18 != 0x08 && h[2]&0xf0 != 0xf0 && h[2]&0x0c != 0x0c
	adts := h[1]&0xf6 == 0xf0 && h[2]>>2&0x0f < 13
	return mp3 || adts
}
