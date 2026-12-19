package p2pagent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Wire format of one stream on p2pnet.ProtoAgentChat. The caller sends one
// JSON line, a Request. The owner answers with one JSON line, a Header, and
// for a chat then streams the body of the answer (the server-sent events of a
// streaming chat completion) until it closes the stream.

const (
	// Version is the protocol version of Request.V.
	Version = 1
	OpList  = "list"
	OpChat  = "chat"

	// MaxRequestBytes bounds the request line, the chat body included.
	MaxRequestBytes = 4 << 20
	maxHeaderBytes  = 1 << 20
)

// Request is the first line of a stream.
type Request struct {
	V  int    `json:"v"`
	Op string `json:"op"`
	// Share is the share to chat with.
	Share string `json:"share,omitempty"`
	// Body is the chat completion request.
	Body json.RawMessage `json:"body,omitempty"`
}

// Info is what a peer learns of a share: no agent ID, no owner account.
type Info struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Header is the first line of the answer.
type Header struct {
	// Status is an HTTP status.
	Status int    `json:"status"`
	Error  string `json:"error,omitempty"`
	Shares []Info `json:"shares,omitempty"`
}

var errTooLarge = errors.New("p2pagent: line too long")

// readLine reads one line of at most max bytes.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		line = append(line, chunk...)
		if len(line) > max {
			return nil, errTooLarge
		}
		if !isPrefix {
			return line, nil
		}
	}
}

func readHeader(r *bufio.Reader) (Header, error) {
	line, err := readLine(r, maxHeaderBytes)
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return Header{}, fmt.Errorf("p2pagent: reading the answer: %w", err)
	}
	var h Header
	if err := json.Unmarshal(line, &h); err != nil {
		return Header{}, fmt.Errorf("p2pagent: bad answer: %w", err)
	}
	return h, nil
}
