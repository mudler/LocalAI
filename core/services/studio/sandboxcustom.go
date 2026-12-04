// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
)

// Custom profiles are the ones an administrator added, each with its own image.
// The list is shared state of the owner, so it is read again each time and
// never kept here. Only the add-on is told an image reference: nothing a person
// or a model reads may carry one.

// sandboxExecution returns the descriptor with the custom profiles after the
// declared ones, and the list it used. A provider that does not declare custom
// profiles gets its own descriptor and no read. On a read error the declared
// descriptor comes back with the error.
func (s *Service) sandboxExecution(ctx context.Context, e *contract.ExecutionDescriptor) (*contract.ExecutionDescriptor, []sandboxpolicy.CustomProfile, error) {
	if e == nil || !e.CustomProfiles || s.d.SandboxCustomProfiles == nil {
		return e, nil, nil
	}
	list, err := s.d.SandboxCustomProfiles(ctx)
	if err != nil {
		return e, nil, err
	}
	return sandboxpolicy.Merge(e, list), list, nil
}

// customUnreadable is why a chat runs base while the list cannot be read.
const customUnreadable = "the custom profiles cannot be read now"

// runsImages says whether the backend of the add-on can run an image of a
// custom profile: the host backend runs none, and off runs nothing. A backend
// that cannot be told counts as one that can, because the add-on falls back to
// base with a notice.
//
// It runs when tools are built and at every command, so its answer must be
// cheap. The execution status is read once in a scope (a turn or a request) and
// answers for isolated and host. Only when it cannot tell (off, or no chat) is
// the add-on's status asked, once in a scope and for at most backendProbeWait.
func (s *Service) runsImages(ctx context.Context, user, addon string) bool {
	// The status of a turn or a request is reused. Without one there is no
	// chat, and the read must still happen inside a scope.
	scope, scoped := ctx.Value(executionObservationKey{}).(*executionObservation)
	if !scoped || scope.user != user {
		var done func()
		ctx, done = s.executionScope(ctx, user, "")
		defer done()
		scope, _ = ctx.Value(executionObservationKey{}).(*executionObservation)
	}
	if iso, ok := s.d.AddonTools.(CommandIsolation); ok {
		switch iso.Isolation(ctx, user, addon) {
		case "isolated":
			return true
		case "host":
			return false
		}
	}
	scope.backendMu.Lock()
	defer scope.backendMu.Unlock()
	if runs, known := scope.backendRuns[addon]; known {
		return runs
	}
	probe, cancel := context.WithTimeout(ctx, backendProbeWait)
	defer cancel()
	// No chat is named: the backend is the same for all of them.
	st := s.imageStatus(probe, user, "", addon)
	runs := st.Active != "host" && st.Setting != "off"
	if scope.backendRuns == nil {
		scope.backendRuns = map[string]bool{}
	}
	scope.backendRuns[addon] = runs
	return runs
}

// backendProbeWait bounds the status read of runsImages. Past it the backend is
// unknown.
const backendProbeWait = 3 * time.Second

// customOf returns the definition of id when it is a custom profile. A profile
// the provider ships wins over a custom one with its ID.
func customOf(declared *contract.ExecutionDescriptor, list []sandboxpolicy.CustomProfile, id string) (sandboxpolicy.CustomProfile, bool) {
	if _, shipped := declared.ProfileByID(id); !shipped {
		for _, c := range list {
			if c.ID == id {
				return c, true
			}
		}
	}
	return sandboxpolicy.CustomProfile{}, false
}

// customCall is what a call of profile id tells the add-on about the custom
// profiles. Nil says nothing, which an add-on without them needs. list must have
// been read: the add-on drops every definition that Live does not name.
func customCall(declared, merged *contract.ExecutionDescriptor, list []sandboxpolicy.CustomProfile, id string) *contract.CustomProfiles {
	if declared == nil || !declared.CustomProfiles {
		return nil
	}
	// Never nil: an empty list tells the add-on that none is left.
	out := &contract.CustomProfiles{Live: make([]string, 0, len(list))}
	for _, c := range list {
		out.Live = append(out.Live, c.ID)
	}
	def, ok := customOf(declared, list, id)
	p, offered := merged.ProfileByID(id)
	if !ok || !offered {
		return out
	}
	tools := make([]string, len(p.Tools))
	for i, t := range p.Tools {
		tools[i] = t.Name
	}
	out.Selected = &contract.ImageProfile{ID: def.ID, Title: def.Title, Image: def.Image,
		CPUs: def.CPUs, MemoryMiB: def.MemoryMiB, DiskMiB: def.DiskMiB, Tools: tools}
	return out
}

// A word with a digest in it: a reference, or a registry URL of one of its
// layers.
var digestWord = regexp.MustCompile(`\S*sha256:[0-9a-f]{64}\S*`)

// withoutImage takes the references out of an error of the add-on about image.
// The add-on gives administrators the real error, and the host shows it in
// pages and tool results that must not name an image.
func withoutImage(text, image string) string {
	const hidden = "the image"
	text = strings.ReplaceAll(text, image, hidden)
	// A name without a slash could be an ordinary word of the message.
	if name, _, _ := strings.Cut(image, "@"); strings.Contains(name, "/") {
		text = strings.ReplaceAll(text, name, hidden)
	}
	return digestWord.ReplaceAllString(text, hidden)
}

// customAbsent is why a custom profile that the add-on reports as absent runs
// base: its backend has no images. A release ships none for a custom profile.
const customAbsent = "the Sandbox cannot run custom images on this host"

// customImageFailed is all that a person who is no administrator reads about
// the image of a custom profile: the real error can name a registry.
const customImageFailed = "its image could not be prepared"

// sandboxSettingsScope stands for the chat in a preparation asked for from the
// settings, where there is none. It only scopes the action: no chat has this ID.
const sandboxSettingsScope = "sandbox-settings"

// PrepareSandboxProfile asks the add-on to prepare the image of a custom
// profile now, so the first chat that uses it does not wait. It only schedules
// the work: the administrator's view shows how it went. The caller must have
// checked that user is an administrator.
func (s *Service) PrepareSandboxProfile(ctx context.Context, user, profile string) error {
	p := principal(user)
	ctx, done := s.executionScope(ctx, p, "")
	defer done()
	cat, ok := s.profileCatalogOf(ctx, p)
	if !ok || !cat.declared.CustomProfiles {
		return ErrNoSandboxProfiles
	}
	if cat.customErr != nil {
		return cat.customErr
	}
	if _, custom := customOf(cat.declared, cat.custom, profile); !custom {
		return ErrSandboxProfileUnknown
	}
	// A backend that runs no custom image has it in the list but not on offer.
	if _, offered := cat.Exec.ProfileByID(profile); !offered {
		return ErrNoSandboxProfiles
	}
	preparer, ok := s.d.AddonTools.(AddonProfilePreparer)
	if !ok {
		return ErrNoSandboxProfiles
	}
	ctx = contract.WithExecutionCall(ctx, contract.ExecutionCall{Custom: customCall(cat.declared, cat.Exec, cat.custom, profile)})
	return preparer.PrepareProfile(ctx, p, sandboxSettingsScope, cat.Addon, profile)
}
