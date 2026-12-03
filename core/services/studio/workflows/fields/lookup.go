package fields

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/url"
	"strconv"
	"strings"
)

// Decode reads JSON for Lookup. Numbers stay json.Number, so a large id
// keeps its digits and 1.0 is not 1.
func Decode(raw []byte) (any, error) {
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after the JSON value")
	}
	return doc, nil
}

// Follow walks the segments of a dot path through decoded JSON: a segment is
// the key of an object or the decimal index of an array. It gives the value
// at the end, and false for a path that is not there.
func Follow(doc any, segs []string) (any, bool) {
	cur := doc
	for _, seg := range segs {
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[seg]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(v) {
				return nil, false
			}
			cur = v[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// Lookup follows a dot path and gives the value there with the type of its
// JSON kind. A JSON null is found with the type "" (it has none).
//
// A segment that is not an index, met at a list, reads that path in each
// item: "message.to.address" on a list of records gives the list of their
// addresses (items without it are left out), so the any-item and
// every-item rules of a condition apply to it. Follow does not do this.
func Lookup(doc any, path string) (any, Type, bool) {
	v, t, _, ok := lookup(doc, path)
	return v, t, ok
}

// lookup is Lookup that also reports whether an item of a list that the path
// reads in each item was left out for lacking the path.
func lookup(doc any, path string) (any, Type, bool, bool) {
	var partial bool
	v, _, ok := spread(doc, strings.Split(path, "."), &partial)
	if !ok {
		return nil, "", partial, false
	}
	return v, TypeOf(v), partial, true
}

// spread walks segs from cur. gathered reports whether the value was gathered
// from the items of a list, so a fan-out inside a fan-out joins the outer
// list instead of nesting in it.
func spread(cur any, segs []string, partial *bool) (v any, gathered, ok bool) {
	for i, seg := range segs {
		switch x := cur.(type) {
		case map[string]any:
			next, found := x[seg]
			if !found {
				return nil, false, false
			}
			cur = next
		case []any:
			if n, err := strconv.Atoi(seg); err == nil {
				if n < 0 || n >= len(x) {
					return nil, false, false
				}
				cur = x[n]
				continue
			}
			out := []any{}
			for _, item := range x {
				got, inner, found := spread(item, segs[i:], partial)
				if !found {
					*partial = true
					continue
				}
				if inner {
					out = append(out, got.([]any)...)
					continue
				}
				out = append(out, got)
			}
			return out, true, len(out) > 0
		default:
			return nil, false, false
		}
	}
	return cur, false, true
}

// TypeOf gives the type of a decoded JSON value: a string is text, even one
// that holds a time, since only a declaration says that. Null has no type.
func TypeOf(v any) Type {
	switch v.(type) {
	case string:
		return Text
	case json.Number, float64, float32, int, int64, int32, uint, uint64, uint32:
		return Number
	case bool:
		return YesNo
	case []any:
		return List
	case map[string]any:
		return Record
	}
	return ""
}

// ScalarText gives a text, number or yes/no value as text, and false for a
// list, a record or null.
func ScalarText(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case json.Number:
		return x.String(), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32), true
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case int32:
		return strconv.FormatInt(int64(x), 10), true
	case uint:
		return strconv.FormatUint(uint64(x), 10), true
	case uint64:
		return strconv.FormatUint(x, 10), true
	case uint32:
		return strconv.FormatUint(uint64(x), 10), true
	}
	return "", false
}

// BodyKey is the key that holds a body that is not a JSON object.
const BodyKey = "body"

// Object turns a received body into the one object that every start
// delivers. A JSON object is used as it is, and a JSON array or scalar
// becomes {"body": value}. A form (application/x-www-form-urlencoded)
// becomes an object of text values, where a repeated key holds a list. Any
// other body becomes {"body": "<text>"}.
func Object(contentType string, body []byte) map[string]any {
	mt, _, _ := mime.ParseMediaType(contentType)
	if mt == "application/x-www-form-urlencoded" {
		if q, err := url.ParseQuery(string(body)); err == nil {
			out := make(map[string]any, len(q))
			for k, vs := range q {
				if len(vs) == 1 {
					out[k] = vs[0]
					continue
				}
				list := make([]any, len(vs))
				for i, v := range vs {
					list[i] = v
				}
				out[k] = list
			}
			return out
		}
	}
	if doc, err := Decode(body); err == nil {
		if obj, ok := doc.(map[string]any); ok {
			return obj
		}
		return map[string]any{BodyKey: doc}
	}
	return map[string]any{BodyKey: string(body)}
}
