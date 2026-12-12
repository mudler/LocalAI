package mcpconns

import (
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Default limits of the files that are kept from one tool result.
const (
	MaxResultFiles     = 10
	MaxResultFileBytes = 64 << 20
)

// FileLimits bounds the files that are kept from one tool result. A value of
// zero or less takes the default.
type FileLimits struct {
	Files int
	Bytes int // of all the files together
}

func (s *Service) fileLimits() FileLimits {
	var l FileLimits
	if s.o.FileLimits != nil {
		l = s.o.FileLimits()
	}
	if l.Files <= 0 {
		l.Files = MaxResultFiles
	}
	if l.Bytes <= 0 {
		l.Bytes = MaxResultFileBytes
	}
	return l
}

// File is a resource that a tool embedded in its result. The name is safe to
// use as a file name and is different from the other names of the result.
type File struct {
	Name, MIMEType string
	Data           []byte
}

// resultFiles takes the embedded resources of a result as files. A note says
// which resource is not kept, and why.
func resultFiles(res *mcp.CallToolResult, hidden []string, limits FileLimits) (files []File, notes []string) {
	used := map[string]bool{}
	total := 0
	for _, ct := range res.Content {
		er, ok := ct.(*mcp.EmbeddedResource)
		if !ok || er.Resource == nil {
			continue
		}
		r := er.Resource
		name := resourceName(scrub(r.URI, hidden))
		data := r.Blob
		if data == nil {
			data = []byte(r.Text)
		}
		drop := func(why string) {
			notes = append(notes, fmt.Sprintf("The file %s was not kept: %s.", name, why))
		}
		switch {
		case len(files) >= limits.Files:
			drop(fmt.Sprintf("a result has more than %d files", limits.Files))
			continue
		case len(data) > limits.Bytes-total:
			drop("the files of one result are over " + byteSize(limits.Bytes))
			continue
		case len(hidden) > 0 && scrub(string(data), hidden) != string(data):
			// Masking would damage the file, so the whole file goes.
			drop("it holds a secret of the connector")
			continue
		}
		name = unusedName(name, used)
		used[name] = true
		total += len(data)
		files = append(files, File{Name: name, MIMEType: scrub(r.MIMEType, hidden), Data: data})
	}
	return files, notes
}

// byteSize writes a limit for a person, in MiB when it is a whole number of
// them.
func byteSize(n int) string {
	if n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

// resourceName is the last segment of a URI, as a safe file name.
func resourceName(uri string) string {
	if u, err := url.Parse(uri); err == nil {
		switch {
		case u.Opaque != "":
			uri = u.Opaque
		case u.Path != "":
			uri = u.Path
		default:
			uri = u.Host // "scheme://name" has no path
		}
	}
	return contract.SafeFileName(uri)
}

// unusedName returns name, or name with a number before the extension when
// used has it already.
func unusedName(name string, used map[string]bool) string {
	ext := path.Ext(name)
	if len(ext) > 16 {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	for n := 2; used[name]; n++ {
		tail := fmt.Sprintf("-%d%s", n, ext)
		cut := stem[:min(len(stem), contract.MaxConnectorFileName-len(tail))]
		name = strings.ToValidUTF8(cut, "") + tail
	}
	return name
}
