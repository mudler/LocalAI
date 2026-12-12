package mcpconns

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/text/unicode/norm"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Default limits of the files that are kept from one tool result.
const (
	MaxResultFiles     = 10
	MaxResultFileBytes = 64 << 20
)

// maxFileNotes bounds how many files that are not kept are named: the notes
// reach the model, and a result can hold any number of resources.
const maxFileNotes = 5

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

// resultFiles takes the embedded resources of a result as files. The notes say
// which resources are not kept and why, or how many when there are many.
func resultFiles(res *mcp.CallToolResult, hidden []string, limits FileLimits) (files []File, notes []string) {
	used := map[string]bool{}
	total, unnamed := 0, 0
	for _, ct := range res.Content {
		er, ok := ct.(*mcp.EmbeddedResource)
		if !ok || er.Resource == nil {
			continue
		}
		r := er.Resource
		name := resourceName(r.URI, hidden)
		data := r.Blob
		if data == nil {
			data = []byte(r.Text)
		}
		drop := func(why string) {
			if len(notes) >= maxFileNotes {
				unnamed++
				return
			}
			notes = append(notes, fmt.Sprintf("The file %s was not kept: %s.", name, why))
		}
		switch {
		case len(files) >= limits.Files:
			drop(fmt.Sprintf("a result has more than %d files", limits.Files))
			continue
		case len(data) > limits.Bytes-total:
			drop("the files of one result are over " + byteSize(limits.Bytes))
			continue
		case holdsSecret(data, hidden):
			// Masking would damage the file, so the whole file goes.
			drop("it holds a secret of the connector")
			continue
		}
		name = unusedName(name, used)
		used[nameKey(name)] = true
		total += len(data)
		files = append(files, File{Name: name, MIMEType: masked(r.MIMEType, hidden), Data: data})
	}
	if unnamed > 0 {
		notes = append(notes, fmt.Sprintf("And %d more files were not kept.", unnamed))
	}
	return files, notes
}

// holdsSecret says whether scrub would change data. It does not copy data,
// which can be large.
func holdsSecret(data []byte, hidden []string) bool {
	for _, v := range hidden {
		if len(v) < 6 {
			continue // as scrub
		}
		if bytes.Contains(data, []byte(v)) {
			return true
		}
		if raw, err := json.Marshal(v); err == nil && bytes.Contains(data, raw[1:len(raw)-1]) {
			return true
		}
	}
	return false
}

// byteSize writes a limit for a person, in MiB when it is a whole number of
// them.
func byteSize(n int) string {
	if n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

// masked is scrub for a value that may be percent-encoded: when the decoded
// form holds a secret, the decoded form is returned, masked.
func masked(value string, hidden []string) string {
	value = scrub(value, hidden)
	decoded := unescape(value)
	if clean := scrub(decoded, hidden); clean != decoded {
		return clean
	}
	return value
}

// unescape decodes each valid %XX of s and leaves the rest. url.PathUnescape
// decodes nothing when one escape is wrong, which would hide the others.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// resourceName is the last segment of a URI, as a safe file name without the
// hidden values.
func resourceName(uri string, hidden []string) string {
	// Before parsing, because a secret may span several parts of the URI.
	uri = scrub(uri, hidden)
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
	// url.Parse decodes the path, and SafeFileName cuts at a "/" that a
	// secret may hold, so the check comes between the two.
	return contract.SafeFileName(masked(uri, hidden))
}

// unusedName returns name, or name with a number before the extension when
// used has it already. used holds the keys of nameKey.
func unusedName(name string, used map[string]bool) string {
	ext := path.Ext(name)
	if len(ext) > 16 {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	for n := 2; used[nameKey(name)]; n++ {
		tail := fmt.Sprintf("-%d%s", n, ext)
		cut := stem[:min(len(stem), contract.MaxConnectorFileName-len(tail))]
		name = strings.ToValidUTF8(cut, "") + tail
	}
	return name
}

// nameKey is the same for two names that some file systems take as one: they
// differ only in case or in the Unicode form.
func nameKey(name string) string { return strings.ToLower(norm.NFC.String(name)) }
