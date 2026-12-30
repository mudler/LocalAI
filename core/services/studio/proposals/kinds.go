package proposals

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/services/studio/projects"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// SourceError marks a failure to read what a change would replace: the cause
// is on the owner's side, not in the content of the proposal. Its text is the
// text of the cause.
type SourceError struct{ Err error }

func (e *SourceError) Error() string { return e.Err.Error() }
func (e *SourceError) Unwrap() error { return e.Err }

// ErrBadTarget means a proposal names a place its kind does not allow.
var ErrBadTarget = errors.New("proposals: this target is not allowed")

// Aim is where a proposal wants to write, as the model and the chat gave it.
type Aim struct {
	Scope contract.ChangeScope
	Agent string // the saved agent of the chat, "" for a plain chat
	// Project is the folder name of the project the chat belongs to, "" for a
	// chat outside any project. The host sets it from the chat, never the model.
	Project string
	Target  string // the name the model gave
	Source  contract.ChangeSource
}

// Kind says how one kind of change maps to a file in the home of the owner
// and how big it may be.
type Kind struct {
	Name contract.ChangeKind
	// Sensitive kinds are never confirmed from a chat that is not Studio; the
	// gate and the confirm lanes read it.
	Sensitive bool
	// Internal kinds are proposed by a tool of the host that has its own
	// checks, never by a model through propose_change: the generic tool does
	// not offer them and refuses their name.
	Internal bool
	// MaxBytes bounds the content; zero means contract.MaxChangeBytes.
	MaxBytes int
	// Path returns the file inside the home that the change writes. For a kind
	// with Files it is the folder that holds the files.
	Path func(Aim) (string, error)
	// Grant is the builtin grant that lets a saved agent propose this kind
	// (memory.write for memory). Empty: no grant is needed.
	Grant string
	// Check judges the content before the proposal is stored and again when
	// the owner confirms, against what the target holds then. Nil: any text
	// that fits the limit.
	Check func(CheckInput) error
	// Files turns the content into the files the change writes, as paths
	// relative to the folder Path returned. Nil: the content is the one file
	// Path returned.
	Files func(content string) ([]FileWrite, error)
	// Dest, when set, replaces the write to the home: Path then only names the
	// target (for example a collection) and the change has no change set.
	Dest *Destination
}

// FileWrite is one file of a change that writes several.
type FileWrite struct {
	Path    string // relative to the folder of the change
	Content string
}

// ApplyInput is what Kind.Prepare, Apply and Undo get for a kind that writes
// somewhere other than the owner's home.
type ApplyInput struct {
	Owner    string
	Proposal contract.ChangeProposal
}

// Destination makes a kind write to a store of its own (a collection of the
// Knowledge, say) instead of a file of the home. A kind with a Destination has
// no change set: Apply writes, Undo takes the write back, and Prepare refuses
// a proposal whose destination cannot take it now. The host still keeps the
// proposal, the audit, the limits and the answer of the owner.
type Destination struct {
	// Prepare judges the destination when the proposal is made and again when
	// the owner confirms. Nil: nothing to check.
	Prepare func(ctx context.Context, in ApplyInput) error
	// Apply writes the change after the owner confirmed.
	Apply func(ctx context.Context, in ApplyInput) error
	// Undo takes an applied change back.
	Undo func(ctx context.Context, in ApplyInput) error
	// Base returns a token of what the change is based on: the version of the
	// thing the owner looked at. The host keeps it in BaseHash when the
	// proposal is made and refuses to apply the change when the token is
	// another one at confirm, so a confirmation never binds to something
	// that changed after the owner saw the card. Nil: nothing to bind.
	Base func(ctx context.Context, in ApplyInput) (string, error)
}

// CheckInput is what Kind.Check judges.
type CheckInput struct {
	Aim     Aim
	Path    string // what Kind.Path returned
	Content string
	// Current is the text of the target now, for a kind with one file.
	Current string
	Exists  bool
	// Read reads another file of the owner's home by its home-relative path,
	// for a rule that depends on a neighbour such as a locked skill of
	// another layer.
	Read func(rel string) (text string, ok bool, err error)
}

// Limit is the content bound of the kind.
func (k Kind) Limit() int {
	switch {
	case k.MaxBytes <= 0:
		return contract.MaxChangeBytes
	case k.MaxBytes > contract.MaxPageChangeBytes:
		return contract.MaxPageChangeBytes
	}
	return k.MaxBytes
}

// Kinds is the set of kinds a host offers. Later features register theirs.
type Kinds struct {
	mu sync.RWMutex
	m  map[contract.ChangeKind]Kind
}

// NewKinds returns the kinds this package defines: memory and profile.
func NewKinds() *Kinds {
	k := &Kinds{m: map[contract.ChangeKind]Kind{}}
	for _, d := range []Kind{memoryKind, profileKind} {
		k.m[d.Name] = d
	}
	return k
}

// Register adds a kind. It refuses a name the contract does not know, a kind
// without Path and a kind that is registered already.
func (k *Kinds) Register(d Kind) error {
	switch {
	case !contract.ValidChangeKind(string(d.Name)):
		return fmt.Errorf("proposals: %q is not a change kind", d.Name)
	case d.Path == nil:
		return fmt.Errorf("proposals: %s has no Path", d.Name)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.m[d.Name]; ok {
		return fmt.Errorf("proposals: %s is registered already", d.Name)
	}
	k.m[d.Name] = d
	return nil
}

// Lookup returns the kind of a name.
func (k *Kinds) Lookup(name string) (Kind, bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	d, ok := k.m[contract.ChangeKind(name)]
	return d, ok
}

// Names lists the registered kinds in contract order.
func (k *Kinds) Names() []contract.ChangeKind {
	k.mu.RLock()
	defer k.mu.RUnlock()
	var out []contract.ChangeKind
	for _, n := range contract.ChangeKinds() {
		if _, ok := k.m[n]; ok {
			out = append(out, n)
		}
	}
	return out
}

var (
	topicFile = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}\.md$`)
	idSafe    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// IDSafe reports whether s can name a saved agent or a binding inside a path.
func IDSafe(s string) bool { return idSafe.MatchString(s) }

// TopicFile reports whether s is a valid name for a memory file, such as
// index.md or food.md.
func TopicFile(s string) bool { return topicFile.MatchString(s) }

// ProjectMemoryDir is the memory folder of a project, relative to the home,
// from the folder name of the project.
func ProjectMemoryDir(project string) string { return "Projects/" + project + "/memory" }

// ProjectOfPath is the folder name of the project whose memory a path inside
// the home names, or "" when the path is not a project memory file.
func ProjectOfPath(rel string) string {
	rest, ok := strings.CutPrefix(rel, "Projects/")
	if !ok {
		return ""
	}
	name, tail, ok := strings.Cut(rest, "/memory/")
	if !ok || !idSafe.MatchString(name) || strings.Contains(tail, "/") {
		return ""
	}
	return name
}

// ChannelDir names the memory folder of one connector conversation: the
// binding and a short hash of the host chat. It uses no platform name.
func ChannelDir(s contract.ChangeSource) string {
	sum := sha256.Sum256([]byte(s.Chat))
	return s.ID + "-" + hex.EncodeToString(sum[:4])
}

var memoryKind = Kind{
	Name:  contract.ChangeMemory,
	Grant: contract.CapMemoryWrite,
	// A project note is written only while the project folder is there, so a
	// confirmation cannot bring back the folder of a deleted project.
	Check: func(in CheckInput) error {
		if in.Aim.Scope != contract.ScopeProject || in.Read == nil {
			return nil
		}
		_, ok, err := in.Read("Projects/" + in.Aim.Project + "/" + projects.ManifestFile)
		switch {
		case err != nil:
			return &SourceError{Err: fmt.Errorf("cannot read the project: %v", err)}
		case !ok:
			return &SourceError{Err: errors.New("the project of this chat is gone")}
		}
		return nil
	},
	Path: func(a Aim) (string, error) {
		if !topicFile.MatchString(a.Target) {
			return "", fmt.Errorf("%w: a memory target is a file name such as index.md or food.md", ErrBadTarget)
		}
		switch a.Scope {
		case contract.ScopeUser:
			return "Memory/" + a.Target, nil
		case contract.ScopeAgent:
			if !idSafe.MatchString(a.Agent) {
				return "", fmt.Errorf("%w: agent memory needs a chat that runs a saved agent", ErrBadTarget)
			}
			return "Memory/agents/" + a.Agent + "/" + a.Target, nil
		case contract.ScopeChannel:
			if !idSafe.MatchString(a.Source.ID) || a.Source.Chat == "" {
				return "", fmt.Errorf("%w: channel memory needs a chat that came from a connector", ErrBadTarget)
			}
			return "Memory/channels/" + ChannelDir(a.Source) + "/" + a.Target, nil
		case contract.ScopeProject:
			if !idSafe.MatchString(a.Project) {
				return "", fmt.Errorf("%w: project memory needs a chat that belongs to a project", ErrBadTarget)
			}
			return ProjectMemoryDir(a.Project) + "/" + a.Target, nil
		}
		return "", fmt.Errorf("%w: unknown scope %q", ErrBadTarget, a.Scope)
	},
}

var profileKind = Kind{
	Name:      contract.ChangeProfile,
	Grant:     contract.CapProfileWrite,
	Sensitive: true,
	MaxBytes:  contract.MaxProfileBytes,
	Path: func(a Aim) (string, error) {
		if a.Scope != contract.ScopeAgent || !idSafe.MatchString(a.Agent) {
			return "", fmt.Errorf("%w: a profile belongs to a saved agent: use scope agent in a chat that runs one", ErrBadTarget)
		}
		return "LocalAI/agents/" + a.Agent + "/profile.md", nil
	},
}
