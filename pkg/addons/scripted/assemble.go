// SPDX-License-Identifier: MIT
package scripted

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/mudler/LocalAI/pkg/addons/zipformat"
)

// Assembled is a zip ready for the staging of the install dialog.
type Assembled struct {
	FileName string
	Zip      []byte
	ID       string
	Version  string
}

// Assemble makes the zip of a script add-on for one platform: the scriptrt
// binary of that platform as the executable, manifest.json, addon.json and the
// files of script/. Tests and skills are not packed: the tests are for the
// author, and the MVP manifest declares no skills. The same bytes go in for
// the same input, so the digest the person sees is the digest that installs.
// The manifest must be the one Derive linted; its platform is set to the
// target here.
func Assemble(src Source, manifest, binary []byte, goos, goarch string) (Assembled, error) {
	if Errors(Lint(manifest)) {
		return Assembled{}, errors.New("the manifest does not pass the script add-on policy")
	}
	if len(binary) == 0 {
		return Assembled{}, fmt.Errorf("there is no scriptrt binary for %s/%s", goos, goarch)
	}
	if goos == "" || goarch == "" {
		return Assembled{}, errors.New("a platform is needed")
	}
	meta, err := ParseMeta(src)
	if err != nil {
		return Assembled{}, err
	}
	exe := HostName
	if goos == "windows" {
		exe += ".exe"
	}
	var doc map[string]any
	if err := json.Unmarshal(manifest, &doc); err != nil {
		return Assembled{}, err
	}
	if doc["id"] != meta.ID || doc["version"] != meta.Version {
		return Assembled{}, errors.New("the manifest is not the one of this source: id or version differ")
	}
	doc["os"], doc["arch"], doc["executable"] = goos, goarch, exe
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return Assembled{}, err
	}
	entries := []zipformat.Entry{
		{Name: "manifest.json", Data: append(out, '\n')},
		{Name: exe, Data: binary, Exec: true},
	}
	paths := sortedPaths(src)
	sort.Strings(paths)
	for _, p := range paths {
		if p == metaFile || strings.HasPrefix(p, "script/") {
			entries = append(entries, zipformat.Entry{Name: p, Data: []byte(src[p])})
		}
	}
	var buf bytes.Buffer
	if err := zipformat.Write(&buf, meta.ID, meta.Version, goos, goarch, exe, entries); err != nil {
		return Assembled{}, err
	}
	return Assembled{FileName: zipformat.FileName(meta.ID, meta.Version, goos, goarch), Zip: buf.Bytes(), ID: meta.ID, Version: meta.Version}, nil
}
