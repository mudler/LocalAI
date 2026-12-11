// Package jsonorder keeps the key order of a JSON document across a round trip
// through Go maps, which marshal their keys sorted by name.
//
// The order carries meaning for tool parameter schemas: llama.cpp builds the
// tool-call grammar from "properties" in document order and lets a model write
// optional properties only in that order. Code keeps working on the map, and
// whoever holds the original bytes re-applies their order when marshaling.
package jsonorder

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
)

// Marshal is json.Marshal with the keys of every object in the order they have
// in like. A key that like does not have follows the others, so v can differ
// from like: changed and added values are kept, removed ones stay removed.
// Array elements are matched by position. A like that is empty or not valid
// JSON changes nothing.
func Marshal(v any, like []byte) (json.RawMessage, error) {
	data, err := json.Marshal(v)
	if err != nil || len(like) == 0 || !json.Valid(like) {
		return data, err
	}
	d, err := parse(data)
	if err != nil {
		return nil, err
	}
	l, err := parse(like)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := write(&out, d, l); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type object struct {
	keys   []string
	values map[string]any
}

// parse reads data in one pass: schemas come from clients, so the cost must not
// grow with the nesting depth.
func parse(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return value(dec)
}

func value(dec *json.Decoder) (any, error) {
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		o := &object{values: map[string]any{}}
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := k.(string)
			if !ok {
				return nil, errors.New("jsonorder: object key is not a string")
			}
			v, err := value(dec)
			if err != nil {
				return nil, err
			}
			if _, seen := o.values[key]; !seen {
				o.keys = append(o.keys, key)
			}
			o.values[key] = v
		}
		return o, end(dec)
	case json.Delim('['):
		list := []any{}
		for dec.More() {
			v, err := value(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		return list, end(dec)
	}
	return token, nil
}

// end consumes the closing delimiter.
func end(dec *json.Decoder) error {
	if _, err := dec.Token(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func write(out *bytes.Buffer, data, like any) error {
	switch d := data.(type) {
	case *object:
		l, ok := like.(*object)
		if !ok {
			l = &object{}
		}
		keys := slices.DeleteFunc(slices.Clone(l.keys), func(k string) bool { _, has := d.values[k]; return !has })
		for _, k := range d.keys {
			if _, has := l.values[k]; !has {
				keys = append(keys, k)
			}
		}
		out.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := scalar(out, k); err != nil {
				return err
			}
			out.WriteByte(':')
			if err := write(out, d.values[k], l.values[k]); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	case []any:
		l, _ := like.([]any)
		out.WriteByte('[')
		for i, v := range d {
			if i > 0 {
				out.WriteByte(',')
			}
			var lv any
			if i < len(l) {
				lv = l[i]
			}
			if err := write(out, v, lv); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	default:
		return scalar(out, d)
	}
	return nil
}

func scalar(out *bytes.Buffer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	out.Write(b)
	return nil
}
