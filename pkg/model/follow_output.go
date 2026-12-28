package model

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

const (
	followInterval = 100 * time.Millisecond
	// maxOutputLine ends a line that has no end, such as a progress bar.
	maxOutputLine = 256 << 10
)

// followOutput gives emit each line that a process writes to the file at path,
// until ended closes and the file is read to its end. The last lines of a
// process that crashes say why, so they must not get lost.
func followOutput(path string, ended <-chan struct{}, emit func(line string)) error {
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
	last := false
	for {
		chunk, err := r.ReadSlice('\n')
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
			return nil
		default:
			select {
			case <-ended:
				last = true // one more read takes what came before the end
			case <-time.After(followInterval):
			}
		}
	}
}
