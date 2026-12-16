// SPDX-License-Identifier: MIT
package sandboxpolicy

import (
	"fmt"
	"slices"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Limits of the profiles an administrator adds.
const (
	MaxCustomProfiles = 5
	// MaxCustomTools leaves room for the base tools under
	// contract.MaxProfileTools.
	MaxCustomTools = 24
	// maxImageChars bounds the stored document: the owner keeps a copy of the
	// policy with each receipt, and ValidImageRef has no length limit.
	maxImageChars = 512
)

// reserved are the profiles a Sandbox release ships. Merge also drops any
// other ID that a later release declares.
var reserved = []string{"base", "media", "office"}

// CustomProfile is a profile an administrator added. A limit of zero means the
// provider's default.
type CustomProfile struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Image is a registry image named by digest.
	Image     string `json:"image"`
	CPUs      int    `json:"cpus"`
	MemoryMiB int    `json:"memory_mib"`
	DiskMiB   int    `json:"disk_mib"`
	// Tools are the programs the image adds to those of the base profile.
	Tools []string `json:"tools"`
}

// profile is c as a profile of the contract with the given tools.
func (c CustomProfile) profile(tools []contract.ProfileTool) contract.ExecutionProfile {
	return contract.ExecutionProfile{ID: c.ID, Title: c.Title, Description: c.Description,
		CPUs: c.CPUs, MemoryMiB: c.MemoryMiB, DiskMiB: c.DiskMiB, Tools: tools}
}

// ValidateCustom checks the profiles an administrator added.
func ValidateCustom(list []CustomProfile) error {
	if len(list) > MaxCustomProfiles {
		return fmt.Errorf("%w: at most %d custom profiles", ErrInvalid, MaxCustomProfiles)
	}
	seen := map[string]bool{}
	for _, c := range list {
		bad := func(format string, a ...any) error {
			return fmt.Errorf("%w: profile %q: %s", ErrInvalid, c.ID, fmt.Sprintf(format, a...))
		}
		switch {
		case !contract.ValidProfileID(c.ID):
			return bad("invalid ID")
		case slices.Contains(reserved, c.ID):
			return bad("the ID is reserved for a shipped profile")
		case seen[c.ID]:
			return bad("repeated ID")
		case len(c.Image) > maxImageChars || !contract.ValidImageRef(c.Image):
			return bad("image must be name@sha256:<digest>, at most %d characters", maxImageChars)
		case c.CPUs < 0 || c.CPUs > contract.MaxProfileCPUs:
			return bad("cpus must be 0 to %d", contract.MaxProfileCPUs)
		case c.MemoryMiB != 0 && (c.MemoryMiB < MinMemoryMiB || c.MemoryMiB > contract.MaxProfileMemoryMiB):
			return bad("memory_mib must be 0 or %d to %d", MinMemoryMiB, contract.MaxProfileMemoryMiB)
		case c.DiskMiB != 0 && (c.DiskMiB < MinDiskMiB || c.DiskMiB > contract.MaxProfileDiskMiB):
			return bad("disk_mib must be 0 or %d to %d", MinDiskMiB, contract.MaxProfileDiskMiB)
		case len(c.Tools) > MaxCustomTools:
			return bad("at most %d tools", MaxCustomTools)
		}
		seen[c.ID] = true
		// The contract checks the texts. It needs one tool, and a custom list
		// may be empty because Merge adds the base tools.
		tools := make([]contract.ProfileTool, len(c.Tools))
		for i, name := range c.Tools {
			tools[i].Name = name
		}
		if len(tools) == 0 {
			tools = []contract.ProfileTool{{Name: "bash"}}
		}
		if err := contract.ValidateExecutionProfile(c.profile(tools)); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
	}
	return nil
}

// Merge returns the descriptor with the custom profiles after the declared
// ones, each with the tools of the base profile and then its own. It returns e
// itself when there is nothing to add, and never changes e. A custom profile
// whose ID is declared, or that is past contract.MaxExecutionProfiles, is left
// out. The list must pass ValidateCustom.
func Merge(e *contract.ExecutionDescriptor, custom []CustomProfile) *contract.ExecutionDescriptor {
	if e == nil || !e.CustomProfiles || len(custom) == 0 {
		return e
	}
	out := *e
	out.Profiles = slices.Clone(e.Profiles)
	base, _ := e.ProfileByID(contract.FallbackProfile)
	for _, c := range custom {
		if len(out.Profiles) >= contract.MaxExecutionProfiles {
			break
		}
		if _, ok := out.ProfileByID(c.ID); ok {
			continue
		}
		tools := slices.Clone(base.Tools)
		seen := map[string]bool{}
		for _, t := range tools {
			seen[t.Name] = true
		}
		for _, name := range c.Tools {
			if len(tools) < contract.MaxProfileTools && !seen[name] {
				tools = append(tools, contract.ProfileTool{Name: name})
				seen[name] = true
			}
		}
		out.Profiles = append(out.Profiles, c.profile(tools))
	}
	return &out
}
