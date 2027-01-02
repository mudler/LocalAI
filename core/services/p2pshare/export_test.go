package p2pshare

import "io"

// WriteFrameForTest and ReadFrameForTest let a spec speak the wire by hand.
func WriteFrameForTest(w io.Writer, v any) error { return writeFrame(w, v) }
func ReadFrameForTest(r io.Reader, v any) error  { return readFrame(r, maxResponse, v) }
