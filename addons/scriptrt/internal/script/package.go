// SPDX-License-Identifier: MIT

// Package script is the runtime of the scriptrt add-on host: it loads an
// add-on package that is made of addon.json and script/main.js, runs the
// script in a goja VM and serves its tools over the add-on protocol.
package script

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/dop251/goja"
)

const (
	// MaxSourceBytes bounds script/main.js, so a person can read it.
	MaxSourceBytes = 256 << 10
	entryPoint     = "script/main.js"
	maxTools       = 32
)

var (
	idPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)
	toolPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

// Meta is addon.json, the only file a generator writes besides the script.
type Meta struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// Tool is a tool the script registered.
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
}

// Package is a loaded script add-on: its metadata, its compiled script and the
// tools that the script registers.
type Package struct {
	Meta    Meta
	dir     string
	program *goja.Program
	tools   map[string]Tool
}

// Load reads and compiles the package in dir and runs its registration once in
// a VM that has the registration API only, to learn the tools.
func Load(dir string) (*Package, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "addon.json"))
	if err != nil {
		return nil, fmt.Errorf("addon.json: %w", err)
	}
	var meta Meta
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&meta); err != nil {
		return nil, fmt.Errorf("addon.json: %w", err)
	}
	if !idPattern.MatchString(meta.ID) {
		return nil, errors.New("addon.json: id must be 2-40 characters of a-z, 0-9 and -, starting with a letter")
	}
	if strings.TrimSpace(meta.Version) == "" {
		return nil, errors.New("addon.json: version is required")
	}
	src, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(entryPoint)))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", entryPoint, err)
	}
	if len(src) > MaxSourceBytes {
		return nil, fmt.Errorf("%s: larger than %d bytes", entryPoint, MaxSourceBytes)
	}
	prog, err := goja.Compile(entryPoint, string(src), false)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", entryPoint, err)
	}
	p := &Package{Meta: meta, dir: dir, program: prog}
	tools, err := p.register()
	if err != nil {
		return nil, err
	}
	p.tools = tools
	return p, nil
}

// ToolNames returns the registered tool names in order.
func (p *Package) ToolNames() []string {
	names := make([]string, 0, len(p.tools))
	for n := range p.tools {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Manifest derives manifest.json from addon.json and the registrations of the
// script, so the author never writes versions, ranges or schemas of the host.
func (p *Package) Manifest() ([]byte, error) {
	names := p.ToolNames()
	defs := make([]map[string]any, 0, len(names))
	for _, n := range names {
		t := p.tools[n]
		defs = append(defs, map[string]any{"name": t.Name, "description": t.Description, "kind": "read", "inputSchema": t.Schema})
	}
	m := map[string]any{
		"schemaVersion": 1,
		"id":            p.Meta.ID,
		"version":       p.Meta.Version,
		"executable":    "scriptrt",
		"os":            runtime.GOOS,
		"arch":          runtime.GOARCH,
		"host":          map[string]int{"min": 1, "max": 1},
		"api":           map[string]int{"min": 2, "max": 2},
		"protocol":      map[string]int{"min": 1, "max": 1},
		"dataFormat":    map[string]int{"min": 1, "max": 1},
		"capabilities":  map[string]any{"tools": names, "toolDefinitions": defs},
	}
	return json.MarshalIndent(m, "", "  ")
}
