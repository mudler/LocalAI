// SPDX-License-Identifier: MIT
package zipformat

import (
	"archive/zip"
	"bytes"
	"io"
	"testing"
)

func TestParseManifestExecutable(t *testing.T) {
	file := []File{{Path: "manifest.json", SHA256: "0000000000000000000000000000000000000000000000000000000000000000", Size: 1}}
	cases := []struct {
		name string
		m    Manifest
		ok   bool
	}{
		{"program with an executable", Manifest{Schema: 1, ID: "a", Version: "1.0.0", OS: "linux", Arch: "amd64", Executable: "bin/a", Files: file}, true},
		{"program without an executable", Manifest{Schema: 1, ID: "a", Version: "1.0.0", OS: "linux", Arch: "amd64", Files: file}, false},
		{"theme without an executable on any platform", Manifest{Schema: 1, ID: "a", Version: "1.0.0", OS: "any", Arch: "any", Files: file}, true},
		{"no executable on a half platform", Manifest{Schema: 1, ID: "a", Version: "1.0.0", OS: "any", Arch: "amd64", Files: file}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := Write(&buf, c.m.ID, c.m.Version, c.m.OS, c.m.Arch, c.m.Executable, []Entry{{Name: "manifest.json", Data: []byte("{")}}); err != nil {
				t.Fatal(err)
			}
			zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
			if err != nil {
				t.Fatal(err)
			}
			rc, err := zr.File[0].Open()
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(rc)
			_, err = ParseManifest(raw)
			if (err == nil) != c.ok {
				t.Fatalf("ok=%v, err=%v", c.ok, err)
			}
		})
	}
}
