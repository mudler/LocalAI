// SPDX-License-Identifier: MIT

// Package brandlayer keeps the branding that an add-on set: a layer over the
// bundled look and under the administrator's own settings. All of it is
// untrusted input that is shown before sign-in, so it is checked when it is
// set and again when it is read from disk.
package brandlayer

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// ErrInvalid is branding that cannot be shown. Its message names the field
	// and never quotes a value.
	ErrInvalid = errors.New("invalid branding")
	// ErrForbidden is a set by a package that may not brand now.
	ErrForbidden = errors.New("this add-on may not set the branding")
	// ErrHeld is a set while another add-on holds the branding.
	ErrHeld = errors.New("another add-on holds the branding")
)

const (
	maxName    = 64
	maxTagline = 160
)

var colour = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// Asset is one image of a layer.
type Asset struct {
	MediaType string `json:"mediaType"`
	Data      []byte `json:"data"`
}

// Layer is what one set holds. Every field is optional, one must be given.
type Layer struct {
	Name        string           `json:"name,omitempty"`
	Tagline     string           `json:"tagline,omitempty"`
	AccentLight string           `json:"accentLight,omitempty"`
	AccentDark  string           `json:"accentDark,omitempty"`
	Assets      map[string]Asset `json:"assets,omitempty"`
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// Check refuses a layer that holds anything that may not be shown.
func (l Layer) Check() error {
	if l.Name == "" && l.Tagline == "" && l.AccentLight == "" && l.AccentDark == "" && len(l.Assets) == 0 {
		return invalid("nothing is set")
	}
	if err := checkText("name", l.Name, maxName); err != nil {
		return err
	}
	if err := checkText("tagline", l.Tagline, maxTagline); err != nil {
		return err
	}
	// The colours are the only values that reach a style sheet.
	for field, c := range map[string]string{"accentLight": l.AccentLight, "accentDark": l.AccentDark} {
		if c != "" && !colour.MatchString(c) {
			return invalid("%s must be a colour as #rrggbb", field)
		}
	}
	for kind, a := range l.Assets {
		if err := CheckAsset(kind, a.MediaType, a.Data); err != nil {
			return err
		}
	}
	return nil
}

// checkText accepts plain one-line text. Control, format (the bidirectional
// overrides and the invisible characters are among them) and separator
// characters could make a name read as something else. The zero width joiner
// and non-joiner are the exception: some scripts and emoji are not written
// without them.
func checkText(field, s string, max int) error {
	if s == "" {
		return nil
	}
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return invalid("%s takes at most %d characters", field, max)
	}
	hidden := func(r rune) bool {
		// A decoder puts U+FFFD where the input was not text.
		if r == '\u200c' || r == '\u200d' {
			return false
		}
		return r == utf8.RuneError || unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Co)
	}
	visible := func(r rune) bool { return !unicode.IsSpace(r) && !unicode.Is(unicode.Cf, r) }
	if !strings.ContainsFunc(s, visible) || strings.ContainsFunc(s, hidden) {
		return invalid("%s must be plain text on one line", field)
	}
	return nil
}

// CheckAsset refuses an image of an unknown kind, over the size limit, or
// whose content is not of the declared type. The message holds no byte of it.
func CheckAsset(kind, mediaType string, data []byte) error {
	if _, ok := DefaultURLs[kind]; !ok {
		return invalid("assets takes logo, logo_horizontal and favicon")
	}
	ext, ok := AssetMimeTypes[mediaType]
	if !ok {
		return invalid("assets.%s.mediaType is not an accepted image type", kind)
	}
	if len(data) > MaxAssetBytes {
		return invalid("assets.%s is larger than %d bytes", kind, MaxAssetBytes)
	}
	if !holds(ext, data) {
		return invalid("assets.%s.data is not an image of its media type", kind)
	}
	return nil
}

func holds(ext string, data []byte) bool {
	switch ext {
	case ".png":
		return bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n"))
	case ".jpg":
		return bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff})
	case ".webp":
		return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
	case ".ico":
		return len(data) > 6 && bytes.HasPrefix(data, []byte{0, 0, 1, 0}) && (data[4] != 0 || data[5] != 0)
	case ".svg":
		return isSVG(data)
	}
	return false
}

// isSVG reports whether data is one well-formed XML document whose root is an
// svg element. It says nothing about scripts inside: the headers the asset is
// served with keep those inert.
func isSVG(data []byte) bool {
	const namespace = "http://www.w3.org/2000/svg"
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	depth, roots := 0, 0
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			return roots == 1 && depth == 0
		}
		if err != nil {
			return false
		}
		switch t := t.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
				if roots > 1 || t.Name.Local != "svg" || (t.Name.Space != namespace && t.Name.Space != "") {
					return false
				}
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) != 0 {
				return false
			}
		}
	}
}
