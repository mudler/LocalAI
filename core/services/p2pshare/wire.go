package p2pshare

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

// A frame is a 4-byte big-endian length and a JSON value.
func writeFrame(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	buf := make([]byte, 4+len(raw))
	binary.BigEndian.PutUint32(buf, uint32(len(raw))) // #nosec G115 -- bounded by the response caps
	copy(buf[4:], raw)
	_, err = w.Write(buf)
	return err
}

func readFrame(r io.Reader, limit uint32, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > limit {
		return fmt.Errorf("p2pshare: frame of %d bytes", n)
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(r, raw); err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}
