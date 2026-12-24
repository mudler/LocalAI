//go:build !linux

package main

import (
	"io"
	"os"
)

// promptFile holds text in a temporary file, positioned at its start.
// There is no memfd outside Linux, and ds4 needs a seekable stdin. The file
// is removed before the text is written, so the text never has a name on
// disk.
func promptFile(text string) (*os.File, error) {
	f, err := os.CreateTemp("", "ds4-tokenize-")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		_ = f.Close()
		return nil, err
	}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
