// SPDX-License-Identifier: MIT

// Package scripted turns the source of a script add-on into a package that the
// normal install path takes. The source is a small folder (addon.json,
// script/main.js, optional tests and skills). The scriptrt host derives the
// manifest from it, Lint judges the derived manifest against the policy for
// code that a chat wrote, and Assemble makes the same zip as any other add-on
// with scriptrt as its executable. Nothing here installs: the file goes to
// the staging of the install dialog, where an administrator decides.
package scripted

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// MaxSourceBytes bounds all the files together, so a person can read them.
	MaxSourceBytes = 256 << 10
	// MaxFiles bounds the number of files of a source.
	MaxFiles = 32
	// HostName is the executable of every script add-on.
	HostName = "scriptrt"

	metaFile  = "addon.json"
	entryFile = "script/main.js"
)

var (
	idPattern    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)
	skillPattern = regexp.MustCompile(`^skills/[a-z0-9][a-z0-9-]{0,63}/SKILL\.md$`)
	jsPattern    = regexp.MustCompile(`^(script|tests)/[A-Za-z0-9._/-]+\.js$`)
)

// Meta is addon.json.
type Meta struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// Source is the files of a script add-on: path to text.
type Source map[string]string

// ParseContent reads the content of a script_addon proposal, {"files": {path:
// text}}, and checks the files with Check.
func ParseContent(content string) (Source, error) {
	var doc struct {
		Files map[string]string `json:"files"`
	}
	dec := json.NewDecoder(strings.NewReader(content))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, errors.New(`the content of a script add-on is {"files": {path: text}}`)
	}
	if err := Check(doc.Files); err != nil {
		return nil, err
	}
	return Source(doc.Files), nil
}

// Check judges the files by their names and sizes, without running anything.
// Only text files of a fixed set of places are allowed: addon.json,
// script/**.js, tests/**.js and skills/<name>/SKILL.md. The expensive checks
// (compile, derive, tests) are those of scriptrt.
func Check(files map[string]string) error {
	if len(files) == 0 {
		return errors.New("a script add-on has no files")
	}
	if len(files) > MaxFiles {
		return fmt.Errorf("a script add-on has at most %d files, this one has %d", MaxFiles, len(files))
	}
	total := 0
	for _, p := range sortedPaths(files) {
		text := files[p]
		switch {
		case path.Clean(p) != p || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\:\x00"):
			return fmt.Errorf("%q is not a plain relative path", p)
		case p != metaFile && !jsPattern.MatchString(p) && !skillPattern.MatchString(p):
			return fmt.Errorf("%q is not a file of a script add-on: use %s, script/*.js, tests/*.js and skills/<name>/SKILL.md", p, metaFile)
		case strings.Contains(p, ".."):
			return fmt.Errorf("%q is not a plain relative path", p)
		case !utf8.ValidString(text) || strings.ContainsRune(text, 0):
			return fmt.Errorf("%s must be text", p)
		}
		total += len(text)
	}
	if total > MaxSourceBytes {
		return fmt.Errorf("the files are %d bytes together and a script add-on may have %d", total, MaxSourceBytes)
	}
	if _, ok := files[entryFile]; !ok {
		return fmt.Errorf("%s is missing: it registers the tools", entryFile)
	}
	_, err := ParseMeta(files)
	return err
}

// ParseMeta reads addon.json of the files.
func ParseMeta(files map[string]string) (Meta, error) {
	raw, ok := files[metaFile]
	if !ok {
		return Meta{}, fmt.Errorf("%s is missing", metaFile)
	}
	var m Meta
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Meta{}, fmt.Errorf("%s: %v", metaFile, err)
	}
	switch {
	case !idPattern.MatchString(m.ID):
		return Meta{}, fmt.Errorf("%s: id is 2-40 characters of a-z, 0-9 and -, starting with a letter", metaFile)
	case strings.TrimSpace(m.Version) == "":
		return Meta{}, fmt.Errorf("%s: version is required", metaFile)
	}
	return m, nil
}

func sortedPaths(files map[string]string) []string {
	out := make([]string, 0, len(files))
	for p := range files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// ValidID reports whether id is the id of a script add-on.
func ValidID(id string) bool { return idPattern.MatchString(id) }
