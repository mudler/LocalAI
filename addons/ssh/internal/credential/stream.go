// SPDX-License-Identifier: MIT
package credential

import (
	"bytes"
	"io"
	"unicode/utf8"

	"golang.org/x/text/transform"
)

// Stream performs ToValidUTF8 followed by the same ordered replacements as
// Scrub. Each transformer retains at most one incomplete rune or match.
func (c *Credential) Stream(dst io.Writer) io.WriteCloser {
	ts := []transform.Transformer{&validText{}}
	for _, s := range c.secrets {
		if s != "" {
			ts = append(ts, literal([]byte(s)))
		}
	}
	return transform.NewWriter(dst, transform.Chain(ts...))
}

type validText struct{ invalid bool }

func (v *validText) Reset() { v.invalid = false }
func (v *validText) Transform(dst, src []byte, eof bool) (nd, ns int, err error) {
	for ns < len(src) {
		p := src[ns:]
		if !eof && !utf8.FullRune(p) {
			return nd, ns, transform.ErrShortSrc
		}
		r, n := utf8.DecodeRune(p)
		invalid := r == utf8.RuneError && n == 1
		b := p[:n]
		if invalid {
			b = []byte("�")
			if v.invalid {
				b = nil
			}
		}
		if len(b) > len(dst)-nd {
			return nd, ns, transform.ErrShortDst
		}
		nd += copy(dst[nd:], b)
		ns += n
		v.invalid = invalid
	}
	return
}

type literal []byte

func (literal) Reset() {}
func (l literal) Transform(dst, src []byte, eof bool) (nd, ns int, err error) {
	for ns < len(src) {
		p := src[ns:]
		i := bytes.IndexByte(p, l[0])
		if i < 0 {
			i = len(p)
		}
		if i > 0 {
			n := copy(dst[nd:], p[:i])
			nd += n
			ns += n
			if n < i {
				return nd, ns, transform.ErrShortDst
			}
			continue
		}
		if bytes.HasPrefix(p, l) {
			if len(dst)-nd < len(Redacted) {
				return nd, ns, transform.ErrShortDst
			}
			nd += copy(dst[nd:], Redacted)
			ns += len(l)
			continue
		}
		if !eof && bytes.HasPrefix(l, p) {
			return nd, ns, transform.ErrShortSrc
		}
		if nd == len(dst) {
			return nd, ns, transform.ErrShortDst
		}
		dst[nd] = p[0]
		nd++
		ns++
	}
	return
}
