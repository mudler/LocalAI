//go:build linux

package main

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// promptFile holds text in a memfd, positioned at its start, so the
// request text stays in memory: ds4 needs a seekable stdin, and a file on
// disk would put the text through the filesystem.
func promptFile(text string) (*os.File, error) {
	fd, err := unix.MemfdCreate("ds4-tokenize", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "ds4-tokenize")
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
