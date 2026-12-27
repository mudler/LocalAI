// SPDX-License-Identifier: MIT
package contract

import (
	"context"
	"sort"
	"strconv"
	"strings"
)

// LanguageFeatureLevel is the feature level from which a host sends
// Request.Language. A host does not send the field to an add-on that declares
// a lower level: the strict request reader of an older SDK refuses a field it
// does not know.
const LanguageFeatureLevel uint64 = 43

// LanguageHeader is the request header with which the web UI says in which
// language the person reads the interface, as a BCP 47 tag such as "it" or
// "pt-BR". It wins over Accept-Language, because the person may have chosen a
// language that differs from the one of the browser.
const LanguageHeader = "X-LocalAI-Language"

// CleanLanguage returns the canonical form of a language tag (primary subtag
// in lower case, a script in title case, a region in upper case) and whether
// the tag is one a request may carry (see ValidLanguageTag). An underscore is
// read as a hyphen, so "pt_br" is "pt-BR".
func CleanLanguage(tag string) (string, bool) {
	tag = strings.ReplaceAll(strings.TrimSpace(tag), "_", "-")
	if !ValidLanguageTag(tag) {
		return "", false
	}
	parts := strings.Split(strings.ToLower(tag), "-")
	for i := 1; i < len(parts); i++ {
		switch p := parts[i]; {
		case len(p) == 2:
			parts[i] = strings.ToUpper(p)
		case len(p) == 4:
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "-"), true
}

// RequestLanguage is the language a person's request asks for: the explicit
// tag (the LanguageHeader) when it is valid, else the first valid tag of the
// Accept-Language header in order of its quality values, else "". The
// wildcard and a malformed or oversized input say nothing. Unlike
// NegotiateLanguage it matches no list, so English is a language like any
// other here.
func RequestLanguage(explicit, acceptLanguage string) string {
	if l, ok := CleanLanguage(explicit); ok {
		return l
	}
	if acceptLanguage == "" || len(acceptLanguage) > maxAcceptLanguageBytes {
		return ""
	}
	type choice struct {
		tag string
		q   float64
	}
	var choices []choice
	for _, part := range strings.Split(acceptLanguage, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		tag, ok := CleanLanguage(fields[0])
		if !ok {
			continue
		}
		q := 1.0
		for _, f := range fields[1:] {
			name, value, found := strings.Cut(strings.TrimSpace(f), "=")
			if !found || strings.TrimSpace(name) != "q" {
				ok = false
				break
			}
			v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil || v < 0 || v > 1 {
				ok = false
				break
			}
			q = v
		}
		if ok && q > 0 {
			choices = append(choices, choice{tag, q})
		}
	}
	if len(choices) == 0 {
		return ""
	}
	sort.SliceStable(choices, func(i, j int) bool { return choices[i].q > choices[j].q })
	return choices[0].tag
}

type languageKey struct{}

// WithLanguage returns a context that carries the language of the person the
// calls made with it work for. Only host code sets it. A tag that is not
// valid (see CleanLanguage) is not stored.
func WithLanguage(ctx context.Context, tag string) context.Context {
	l, ok := CleanLanguage(tag)
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, languageKey{}, l)
}

// LanguageFrom returns the language the context carries, or "".
func LanguageFrom(ctx context.Context) string {
	l, _ := ctx.Value(languageKey{}).(string)
	return l
}
