// SPDX-License-Identifier: MIT

package script

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/dop251/goja"
)

const (
	maxValueBytes = 1 << 20
	maxStoreBytes = 16 << 20
	maxKeys       = 1024
)

var keyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// store is a JSON key-value store in one directory, the only place a script
// can keep anything. One file per key, written atomically.
type store struct{ dir string }

func (s *store) path(key string) (string, error) {
	if !keyPattern.MatchString(key) || strings.Contains(key, "..") {
		return "", errors.New("invalid storage key: use 1-64 characters of A-Z a-z 0-9 . _ -")
	}
	return filepath.Join(s.dir, key+".json"), nil
}

func (s *store) get(key string) ([]byte, error) {
	p, err := s.path(key)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

func (s *store) set(key string, value []byte) error {
	p, err := s.path(key)
	if err != nil {
		return err
	}
	if len(value) > maxValueBytes {
		return fmt.Errorf("storage value larger than %d bytes", maxValueBytes)
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	used, n, err := s.usage()
	if err != nil {
		return err
	}
	var old int64
	if fi, err := os.Stat(p); err == nil {
		old = fi.Size()
	} else if n >= maxKeys {
		return errors.New("storage has too many keys")
	}
	if used-old+int64(len(value)) > maxStoreBytes {
		return errors.New("storage is full")
	}
	tmp, err := os.CreateTemp(s.dir, ".tmp-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(value)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

func (s *store) delete(key string) error {
	p, err := s.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *store) list(prefix string) ([]string, error) {
	ents, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	keys := []string{}
	for _, e := range ents {
		n, ok := strings.CutSuffix(e.Name(), ".json")
		if ok && !e.IsDir() && strings.HasPrefix(n, prefix) {
			keys = append(keys, n)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

func (s *store) usage() (int64, int, error) {
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, 0, err
	}
	var total int64
	n := 0
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			total += fi.Size()
			n++
		}
	}
	return total, n, nil
}

// bindStorage binds storage.get/set/delete/list. Values are JSON.
func bindStorage(vm *goja.Runtime, s *store) {
	throw := func(err error) { panic(vm.NewGoError(err)) }
	o := vm.NewObject()
	_ = o.Set("get", func(call goja.FunctionCall) goja.Value {
		b, err := s.get(call.Argument(0).String())
		if err != nil {
			throw(err)
		}
		if b == nil {
			return goja.Null()
		}
		v, err := parseJSON(vm, string(b))
		if err != nil {
			throw(errors.New("stored value is not valid JSON"))
		}
		return v
	})
	_ = o.Set("set", func(call goja.FunctionCall) goja.Value {
		raw, err := stringify(vm, call.Argument(1))
		if err != nil {
			throw(err)
		}
		if !json.Valid([]byte(raw)) {
			throw(errors.New("value is not JSON"))
		}
		if err := s.set(call.Argument(0).String(), []byte(raw)); err != nil {
			throw(err)
		}
		return goja.Undefined()
	})
	_ = o.Set("delete", func(call goja.FunctionCall) goja.Value {
		if err := s.delete(call.Argument(0).String()); err != nil {
			throw(err)
		}
		return goja.Undefined()
	})
	_ = o.Set("list", func(call goja.FunctionCall) goja.Value {
		prefix := ""
		if a := call.Argument(0); !goja.IsUndefined(a) {
			prefix = a.String()
		}
		keys, err := s.list(prefix)
		if err != nil {
			throw(err)
		}
		return vm.ToValue(keys)
	})
	_ = vm.Set("storage", o)
}
