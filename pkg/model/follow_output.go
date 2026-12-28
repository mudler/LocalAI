package model

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/mudler/xlog"
)

const (
	followInterval = 100 * time.Millisecond
	// maxOutputLine ends a line that has no end, such as a progress bar.
	maxOutputLine = 256 << 10
)

// followOutput gives emit each line that a process writes to the file at path,
// until ended closes and the file is read to its end. The last lines of a
// process that crashes say why, so they must not get lost.
//
// Output that is read while hidden returns true must not stay on the disk
// either: the file is emptied as soon as it is read to its end. The process
// appends, so it goes on at the start of the empty file.
func followOutput(path string, ended <-chan struct{}, hidden func() bool, emit func(line string)) error {
	// #nosec G304 -- the output file of a process that this package started.
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	r := bufio.NewReader(f)
	var partial strings.Builder
	flush := func() {
		emit(strings.TrimRight(partial.String(), "\r\n"))
		partial.Reset()
	}
	secret := false // the file holds output that was read while hidden
	remove := func() {
		if !secret {
			return
		}
		if err := os.Truncate(path, 0); err != nil {
			xlog.Warn("Could not remove the hidden output of a backend from its output file", "path", path, "error", err)
			return
		}
		secret = false
		if _, err := f.Seek(0, io.SeekStart); err == nil {
			r.Reset(f)
		}
	}
	last := false
	for {
		chunk, err := r.ReadSlice('\n')
		secret = secret || (len(chunk) > 0 && hidden())
		partial.Write(chunk)
		switch {
		case err == nil || partial.Len() >= maxOutputLine:
			flush()
		case errors.Is(err, bufio.ErrBufferFull):
		case !errors.Is(err, io.EOF):
			return err
		case last:
			if partial.Len() > 0 {
				flush()
			}
			remove()
			return nil
		default:
			remove()
			select {
			case <-ended:
				last = true // one more read takes what came before the end
			case <-time.After(followInterval):
			}
		}
	}
}
