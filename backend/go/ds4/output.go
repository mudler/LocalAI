package main

import (
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
)

// serverOutput reads the output of one ds4-server start, line by line.
//
// It notes when this start's ds4-server says it listens on its port:
// ds4-server binds the port only once the model is loaded, and until then
// another local process could bind it and answer the ready probe in its
// place.
//
// It also cuts the model's text out of upstream's two warnings about an
// invalid tool call, so another request's answer never reaches an error or
// a log. The first holds the answer's first min(text_len, 300) bytes after
// "text_snippet: ", the second up to 500 bytes of it, from the tool call
// on, after "dsml_snippet: ". A snippet can span lines and hold any bytes,
// a log line included, so the lines it spans are dropped by its length in
// bytes, whatever they look like: the first's length is in its line, and
// the second is taken at its 500 bytes, at the cost of the log lines that
// follow a shorter one. Upstream stops a snippet at a NUL byte, which makes
// the count too long and can reach the next warning: a warning among the
// lines dropped makes the drop longer, never shorter.
//
// It cuts the ids and names out of upstream's summary of an answer's tool
// calls too: the names are the model's text, and ds4-server keeps each call
// under its id for a later request that names it. The line ends with the
// names' "]"; when it does not, a name spans lines, and the lines up to the
// next one with a time stamp are dropped.
type serverOutput struct {
	listening string
	ready     atomic.Bool
	skip      int  // bytes of a snippet that the next lines still hold
	names     bool // the lines up to the next stamped one hold tool names
}

func newServerOutput(port int) *serverOutput {
	return &serverOutput{listening: "ds4-server: listening on http://127.0.0.1:" + strconv.Itoa(port)}
}

const (
	textSnippetMax = 300
	dsmlSnippetMax = 500
)

var (
	// server_log starts each line with strftime's "%m%d %H:%M:%S ". It
	// colours a line only on a terminal, never on the pipe it writes to
	// here, so every other byte of a line is counted as it is.
	logStamp = regexp.MustCompile(`^[0-9]{4} [0-9]{2}:[0-9]{2}:[0-9]{2} `)
	// The two warnings, matched on upstream's whole text before each
	// snippet: the first match in a line is upstream's, as the model's
	// text comes after it.
	textSnippet = regexp.MustCompile(`^.*? invalid tool call returned as assistant text finish=\S* \[text_len=([0-9]+) saw_start=-?[0-9]+ saw_end=-?[0-9]+ text_snippet: `)
	dsmlSnippet = regexp.MustCompile(`^.*? invalid tool call dsml_snippet: `)
	// The summary of tool calls up to its ids, which come before the names.
	toolCalls = regexp.MustCompile(`^.*? ds4-server: tool calls ctx=.*? ids=\[`)
)

// line is sidecar.Config.Output for this start. A line keeps its carriage
// return, so that len counts every byte.
func (o *serverOutput) line(l string) string {
	if o.skip > 0 {
		o.skip -= len(l) + 1
		if _, skip := o.warning(l); skip > o.skip {
			o.skip = skip
		}
		return ""
	}
	stamp := logStamp.FindString(l)
	if o.names {
		if stamp == "" {
			return ""
		}
		o.names = false
	}
	if stamp != "" && l[len(stamp):] == o.listening {
		o.ready.Store(true)
		return l
	}
	if end, skip := o.warning(l); end >= 0 {
		o.skip = skip
		return strings.TrimSuffix(l[:end], " ")
	}
	if stamp != "" {
		if m := toolCalls.FindStringIndex(l); m != nil {
			o.names = !strings.HasSuffix(strings.TrimSuffix(l, "\r"), "]")
			return strings.TrimSuffix(l[:m[1]], " ids=[")
		}
	}
	return l
}

// warning finds upstream's warning in l: where its snippet starts, and how
// many bytes of the snippet the next lines hold. It returns -1 when l is
// not a warning.
func (o *serverOutput) warning(l string) (int, int) {
	if logStamp.FindString(l) == "" {
		return -1, 0
	}
	t := textSnippet.FindStringSubmatchIndex(l)
	d := dsmlSnippet.FindStringIndex(l)
	switch {
	case t != nil && (d == nil || t[1] < d[1]):
		n := textSnippetMax
		if v, err := strconv.Atoi(l[t[2]:t[3]]); err == nil && v < n {
			n = v
		}
		// The line ends with "]" after the snippet.
		return t[1], n - (len(l) - t[1])
	case d != nil:
		// The snippet starts with the tool call's opening tag: an empty
		// first line is an empty snippet.
		if d[1] == len(l) {
			return d[1], 0
		}
		return d[1], dsmlSnippetMax - (len(l) - d[1])
	}
	return -1, 0
}
